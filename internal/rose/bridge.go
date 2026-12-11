// Package rose connects to the local WebSocket bridge of Rose
// (https://github.com/Alban1911/Rose), the League skin changer, to tell it
// which skin to inject and to read what it will inject.
//
// Rose's bridge listens on the first free port of 127.0.0.1:50000-50099,
// writes it to %LOCALAPPDATA%\Rose\state\bridge_port.txt and answers
// GET /bridge-port with it. Clients that send no browser Origin header (like
// this one) are accepted. Rose pings every 20 s and sends nothing on
// connect: state arrives with the next broadcast.
package rose

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	firstPort = 50000
	portCount = 100
)

// ForwardedTypes are the Rose broadcasts relayed to the phone.
var ForwardedTypes = map[string]bool{
	"skin-state":        true,
	"chroma-state":      true,
	"phase-change":      true,
	"champion-locked":   true,
	"random-mode-state": true,
	"historic-state":    true,
	"custom-mod-state":  true,
	"skip-base-skin":    true,
	// At the injection threshold: later choices are ignored (Rose 1.6+).
	"custom-mods-locked": true,
}

// perGame are the states that describe one champion select: forgotten when
// a new one starts, so the phone never shows the skin of the last game.
var perGame = []string{"skin-state", "chroma-state", "historic-state", "random-mode-state", "custom-mod-state", "custom-mods-locked"}

// Bridge keeps a connection to Rose.
type Bridge struct {
	// OnMessage receives every forwarded Rose message (and local ones, see
	// Local).
	OnMessage func(msgType string, raw json.RawMessage)
	// OnStatus is called on connect/disconnect.
	OnStatus func(connected bool, port int)
	// Addr, when set, is dialed instead of looking for Rose (tests).
	Addr string

	mu        sync.Mutex
	conn      *websocket.Conn
	port      int
	lastState map[string]json.RawMessage
	writeMu   sync.Mutex
}

// Connected reports whether Rose's bridge is reachable.
func (b *Bridge) Connected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn != nil
}

// Snapshot returns the last message of every forwarded type.
func (b *Bridge) Snapshot() map[string]json.RawMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]json.RawMessage, len(b.lastState))
	for k, v := range b.lastState {
		out[k] = v
	}
	return out
}

// Send writes a JSON message to Rose.
func (b *Bridge) Send(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("Rose n'est pas lancé sur le PC")
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return conn.WriteMessage(websocket.TextMessage, data)
}

// Local records a state that did not come from Rose (what the phone made
// Rose choose, which Rose does not report) and passes it on like a Rose
// message.
func (b *Bridge) Local(msgType string, msg any) {
	raw, err := json.Marshal(msg)
	if err != nil {
		return
	}
	b.mu.Lock()
	if b.lastState != nil {
		b.lastState[msgType] = raw
	}
	b.mu.Unlock()
	if b.OnMessage != nil {
		b.OnMessage(msgType, raw)
	}
}

// Forget drops the per-game states (new champion select) and tells the
// phone with empty messages.
func (b *Bridge) Forget() {
	b.mu.Lock()
	var dropped []string
	for _, t := range perGame {
		if _, ok := b.lastState[t]; ok {
			delete(b.lastState, t)
			dropped = append(dropped, t)
		}
	}
	b.mu.Unlock()
	if b.OnMessage == nil {
		return
	}
	for _, t := range dropped {
		raw, _ := json.Marshal(map[string]any{"type": t})
		b.OnMessage(t, raw)
	}
}

// Run keeps trying to connect until ctx is cancelled.
func (b *Bridge) Run(ctx context.Context) {
	logged := false
	wait := 2 * time.Second
	for ctx.Err() == nil {
		port, target := 1, b.Addr
		if b.Addr == "" {
			port = discoverPort(ctx)
			target = fmt.Sprintf("ws://127.0.0.1:%d/", port)
		}
		if port == 0 {
			// Rose is not running: look again, less and less often.
			sleep(ctx, wait)
			wait = min(wait*2, 15*time.Second)
			continue
		}
		wait = 2 * time.Second
		dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
		conn, _, err := dialer.DialContext(ctx, target, nil)
		if err != nil {
			if !logged {
				log.Printf("[Rose] Bridge found on port %d but connection failed: %v", port, err)
				logged = true
			}
			sleep(ctx, 3*time.Second)
			continue
		}
		logged = false
		conn.SetReadLimit(16 << 20)
		// Rose pings every 20 s: without one for a minute it is hung.
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		conn.SetPingHandler(func(data string) error {
			_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
			// WriteControl may run alongside other writes (gorilla).
			return conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(3*time.Second))
		})
		b.mu.Lock()
		b.conn = conn
		b.port = port
		b.lastState = map[string]json.RawMessage{}
		b.mu.Unlock()
		log.Printf("[Rose] Connected to Rose's bridge on port %d", port)
		if b.OnStatus != nil {
			b.OnStatus(true, port)
		}

		done := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = conn.Close()
			case <-done:
			}
		}()
		b.readLoop(conn)
		close(done)

		b.mu.Lock()
		b.conn = nil
		b.lastState = nil
		b.mu.Unlock()
		_ = conn.Close()
		log.Printf("[Rose] Disconnected from Rose's bridge")
		if b.OnStatus != nil {
			b.OnStatus(false, 0)
		}
		sleep(ctx, 2*time.Second)
	}
}

func (b *Bridge) readLoop(conn *websocket.Conn) {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		var head struct {
			Type   string `json:"type"`
			Locked *bool  `json:"locked"`
			Phase  string `json:"phase"`
		}
		if json.Unmarshal(data, &head) != nil || !ForwardedTypes[head.Type] {
			continue
		}
		// A new champion select (Rose says "not locked" on entering one) or
		// the end of the game: the skins chosen before are history.
		newGame := (head.Type == "champion-locked" && head.Locked != nil && !*head.Locked) ||
			(head.Type == "phase-change" && EndsGame(head.Phase))
		if newGame {
			b.Forget()
		}
		raw := json.RawMessage(append([]byte(nil), data...))
		b.mu.Lock()
		if b.lastState != nil {
			b.lastState[head.Type] = raw
		}
		b.mu.Unlock()
		if b.OnMessage != nil {
			b.OnMessage(head.Type, raw)
		}
	}
}

// EndsGame reports gameflow phases after which no skin choice remains.
func EndsGame(phase string) bool {
	switch phase {
	case "None", "Lobby", "Matchmaking", "ReadyCheck", "EndOfGame", "PreEndOfGame", "WaitingForStats":
		return true
	}
	return false
}

// discoverPort returns the bridge port, or 0. Like Rose's own plugin: the
// port Rose wrote down, then 50000 and 50001, then the whole range.
func discoverPort(ctx context.Context) int {
	client := &http.Client{Timeout: 600 * time.Millisecond}
	ask := func(ctx context.Context, p int) int {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/bridge-port", p), nil)
		if err != nil {
			return 0
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return 0
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 32))
		if port, err := strconv.Atoi(strings.TrimSpace(string(body))); err == nil && port > 0 {
			return port
		}
		return 0
	}
	for _, p := range append(writtenPorts(), firstPort, firstPort+1) {
		if port := ask(ctx, p); port != 0 {
			return port
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	found := make(chan int, portCount)
	var wg sync.WaitGroup
	for p := firstPort + 2; p < firstPort+portCount; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			if port := ask(ctx, p); port != 0 {
				found <- port
			}
		}(p)
	}
	go func() {
		wg.Wait()
		close(found)
	}()
	for port := range found {
		return port
	}
	return 0
}

// writtenPorts reads the port Rose saved for its plugins, if any.
func writtenPorts() []int {
	dir := os.Getenv("LOCALAPPDATA")
	if dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "Rose", "state", "bridge_port.txt"))
	if err != nil {
		return nil
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || port < firstPort || port >= firstPort+portCount {
		return nil
	}
	return []int{port}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
