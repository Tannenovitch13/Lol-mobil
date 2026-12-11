package main

import (
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// fakeRose imitates the bridge of Rose 1.6.3 as LolMobil relies on it:
//   - {"skin": name} (what ROSE-SkinMonitor sends from the client's
//     carousel) is only taken once the champion is locked, matched exactly
//     against that champion's skins, de-duplicated, answered with
//     "skin-state" (silence when nothing matches);
//   - {"type":"chroma-selection"} sets the skin or chroma to inject from its
//     id, at any time, answered with "chroma-state" only;
//   - on lock Rose forgets the choice, says "champion-locked" and replays
//     the last carousel name (which is what overrode a choice made before);
//   - "phase-change" on every gameflow phase, "champion-locked false" when a
//     champion select starts.
//
// GET /mock/rose-state tells what it would inject.
type fakeRose struct {
	mu          sync.Mutex
	conns       map[*websocket.Conn]bool
	locked      int    // locked champion id
	lastText    string // last hovered name, kept even before lock
	lastName    string // de-duplication
	hovered     int    // last_hovered_skin_id: what is injected
	chroma      int    // selected_chroma_id
	selections  int    // chroma-selection messages received
	skinStates  int    // skin-state broadcasts
	lastPhase   string
	carouselFor func(champID int) []map[string]any
}

var rose = &fakeRose{conns: map[*websocket.Conn]bool{}, carouselFor: carouselSkins}

// broadcast sends to every bridge client (r.mu held).
func (r *fakeRose) broadcast(v any) {
	data, _ := json.Marshal(v)
	for c := range r.conns {
		_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = c.WriteMessage(websocket.TextMessage, data)
	}
}

// match finds a skin of the locked champion by its exact name (r.mu held).
func (r *fakeRose) match(name string) (int, string) {
	if r.locked == 0 {
		return 0, ""
	}
	for _, s := range r.carouselFor(r.locked) {
		if s["name"] == name {
			return s["id"].(int), name
		}
	}
	return 0, ""
}

// hover handles a carousel name (r.mu held).
func (r *fakeRose) hover(name string) {
	r.lastText = name
	if r.locked == 0 || name == r.lastName {
		return
	}
	id, matched := r.match(name)
	if id == 0 {
		log.Printf("[mock Rose] no match for %q", name)
		return
	}
	r.lastName = name
	if r.chroma != 0 && (r.chroma/100) != (id/100) {
		r.chroma = 0
	}
	r.hovered = id
	r.skinStates++
	log.Printf("[mock Rose] skin detected %q -> %d", name, id)
	r.broadcast(map[string]any{"type": "skin-state", "skinName": matched, "skinId": id, "championId": id / 1000, "hasChromas": false})
}

// lock imitates Rose seeing the player's champion locked (or swapped).
func (r *fakeRose) lock(champID int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if champID <= 0 || champID == r.locked {
		return
	}
	r.locked = champID
	r.hovered, r.chroma, r.lastName = 0, 0, ""
	r.broadcast(map[string]any{"type": "champion-locked", "locked": true, "timestamp": time.Now().UnixMilli()})
	if r.lastText != "" {
		r.hover(r.lastText) // the replay of the cached carousel name
	}
}

// champSelect imitates a new champion select.
func (r *fakeRose) champSelect() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.locked, r.hovered, r.chroma, r.lastName, r.lastText = 0, 0, 0, "", ""
	r.broadcast(map[string]any{"type": "champion-locked", "locked": false, "timestamp": time.Now().UnixMilli()})
}

func (r *fakeRose) phase(p string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p == r.lastPhase {
		return
	}
	r.lastPhase = p
	if p != "ChampSelect" && p != "GameStart" && p != "InProgress" {
		r.locked, r.hovered, r.chroma, r.lastName = 0, 0, 0, ""
	}
	r.broadcast(map[string]any{"type": "phase-change", "phase": p, "timestamp": time.Now().UnixMilli()})
}

func runRose() {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	mux := http.NewServeMux()
	mux.HandleFunc("/bridge-port", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = w.Write([]byte("50000"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			http.NotFound(w, r)
			return
		}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		rose.mu.Lock()
		rose.conns[conn] = true
		rose.mu.Unlock()
		defer func() {
			rose.mu.Lock()
			delete(rose.conns, conn)
			rose.mu.Unlock()
			conn.Close()
		}()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg map[string]any
			if json.Unmarshal(data, &msg) != nil {
				continue
			}
			rose.mu.Lock()
			switch {
			case msg["type"] == "chroma-selection":
				id, _ := msg["chromaId"].(float64)
				if id == 0 {
					id, _ = msg["skinId"].(float64)
				}
				if id != 0 {
					rose.selections++
					rose.chroma, rose.hovered = int(id), int(id)
					log.Printf("[mock Rose] chroma-selection %d", int(id))
					rose.broadcast(map[string]any{"type": "chroma-state", "selectedChromaId": int(id), "chromaColor": nil,
						"chromaColors": nil, "currentSkinId": int(id), "timestamp": time.Now().UnixMilli()})
				}
			case msg["type"] == nil:
				if name, ok := msg["skin"].(string); ok && name != "" {
					rose.hover(name)
				}
			}
			rose.mu.Unlock()
		}
	})
	log.Printf("mock Rose bridge on http://127.0.0.1:50000")
	if err := http.ListenAndServe("127.0.0.1:50000", mux); err != nil {
		log.Printf("mock Rose: %v", err)
	}
}

// serveRoseState answers GET /mock/rose-state: what Rose would inject.
func serveRoseState(w http.ResponseWriter) {
	rose.mu.Lock()
	defer rose.mu.Unlock()
	writeJSON(w, 200, map[string]any{
		"lockedChampionId": rose.locked, "injectSkinId": rose.hovered, "selectedChromaId": rose.chroma,
		"selections": rose.selections, "skinStates": rose.skinStates,
	})
}
