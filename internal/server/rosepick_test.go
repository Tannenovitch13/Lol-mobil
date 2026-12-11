package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/tannenovitch13/lol-mobil/internal/config"
	"github.com/tannenovitch13/lol-mobil/internal/lcu"
	"github.com/tannenovitch13/lol-mobil/internal/pengu"
	"github.com/tannenovitch13/lol-mobil/internal/rose"
)

// fakeRoseBridge answers chroma-selection with chroma-state like Rose and
// records the ids it was sent.
type fakeRoseBridge struct {
	mu   sync.Mutex
	conn *websocket.Conn
	ids  []int64
}

func (f *fakeRoseBridge) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.conn = conn
	f.mu.Unlock()
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var m struct {
			Type     string `json:"type"`
			ChromaID int64  `json:"chromaId"`
		}
		if json.Unmarshal(data, &m) != nil || m.Type != "chroma-selection" {
			continue
		}
		f.mu.Lock()
		f.ids = append(f.ids, m.ChromaID)
		f.mu.Unlock()
		f.send(map[string]any{"type": "chroma-state", "selectedChromaId": m.ChromaID})
	}
}

func (f *fakeRoseBridge) send(v any) {
	data, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil {
		_ = f.conn.WriteMessage(websocket.TextMessage, data)
	}
}

func (f *fakeRoseBridge) count(id int64) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, x := range f.ids {
		if x == id {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The phone's choice reaches Rose, survives Rose replaying the carousel's
// skin when the champion gets locked, and gives way when the player changes
// the skin in the client later.
func TestPhoneSkinChoiceThroughRose(t *testing.T) {
	fake := &fakeRoseBridge{}
	ts := httptest.NewServer(http.HandlerFunc(fake.serve))
	defer ts.Close()
	bridge := &rose.Bridge{Addr: "ws" + strings.TrimPrefix(ts.URL, "http") + "/"}
	s := &Server{Cfg: &config.Config{}, LCU: &lcu.Connector{}, Rose: bridge, Plugin: &pengu.Hub{}}
	bridge.OnMessage = s.OnRoseMessage
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go bridge.Run(ctx)
	waitFor(t, "the bridge", 3*time.Second, bridge.Connected)

	confirmed, err := s.roseSelect(ctx, 103, 103005, 103005, "Pulsefire Ahri", false)
	if err != nil || !confirmed {
		t.Fatalf("roseSelect: confirmed=%v err=%v", confirmed, err)
	}
	var shown struct {
		SkinName string `json:"skinName"`
		Source   string `json:"source"`
	}
	_ = json.Unmarshal(bridge.Snapshot()["skin-state"], &shown)
	if shown.SkinName != "Pulsefire Ahri" || shown.Source != "phone" {
		t.Fatalf("phone not told what Rose injects: %+v", shown)
	}

	// Another champion's skin is refused before Rose would refuse it.
	if _, err := s.roseSelect(ctx, 103, 22001, 22001, "x", false); err == nil {
		t.Fatal("skin of another champion accepted")
	}
	s.picker.set(&rosePick{championID: 103, skinID: 103005, baseSkinID: 103005, skinName: "Pulsefire Ahri"})

	// Lock: Rose forgets and replays the carousel's skin; the choice is sent again.
	before := fake.count(103005)
	fake.send(map[string]any{"type": "champion-locked", "locked": true})
	fake.send(map[string]any{"type": "skin-state", "skinName": "Ahri", "skinId": 103000, "championId": 103})
	waitFor(t, "the choice sent again after the lock", 3*time.Second, func() bool { return fake.count(103005) > before })

	// Later, a skin picked in the client wins.
	s.picker.mu.Lock()
	s.picker.pick.assertUntil = time.Now()
	s.picker.mu.Unlock()
	fake.send(map[string]any{"type": "skin-state", "skinName": "Arcade Ahri", "skinId": 103001, "championId": 103})
	waitFor(t, "the choice dropped", 2*time.Second, func() bool { return s.picker.current() == nil })

	// A chroma goes after its skin (Rose's forms compare with the current skin).
	if ok, err := s.roseSelect(ctx, 103, 103051, 103003, "PROJET : Ahri", true); err != nil || !ok {
		t.Fatalf("chroma: ok=%v err=%v", ok, err)
	}
	if fake.count(103003) != 1 || fake.count(103051) != 1 {
		t.Fatalf("chroma not sent after its skin: %v", fake.ids)
	}

	// A new champion select forgets the choice and what the phone was shown.
	fake.send(map[string]any{"type": "champion-locked", "locked": false})
	waitFor(t, "the choice forgotten", 2*time.Second, func() bool {
		return s.picker.current() == nil && len(bridge.Snapshot()["skin-state"]) == 0
	})
}
