package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"sync"
	"time"

	"github.com/tannenovitch13/lol-mobil/internal/mqtt"
)

// DefaultBrokers are free public MQTT brokers (WebSocket over TLS). No
// account is needed; they only ever see the room id and ciphertext.
var DefaultBrokers = []string{
	"wss://broker.hivemq.com:8884/mqtt",
	"wss://broker.emqx.io:8084/mqtt",
	"wss://test.mosquitto.org:8081/mqtt",
}

// Topics used in a room (same in web/js/mqtt.js and Remote.kt):
//
//	lolmobil/v1/<room>/host      phone -> PC frames {"t":"open"|"msg"|"close","c":id,"d":ciphertext}
//	lolmobil/v1/<room>/c/<id>    PC -> phone ciphertext
//	lolmobil/v1/<room>/presence  retained "1" while the PC is connected, "0" otherwise
func topicPrefix(room string) string { return "lolmobil/v1/" + room }

// MQTTHost makes the companion reachable through public MQTT brokers. It
// listens on every broker at once, so a phone can use whichever one its
// network reaches.
type MQTTHost struct {
	Brokers    []string
	Keys       *Keys
	NewSession func(id string, send func(data []byte) error) Session
	OnStatus   func(connected bool)

	mu        sync.Mutex
	connected map[string]bool
}

// Connected reports whether at least one broker is connected.
func (h *MQTTHost) Connected() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ok := range h.connected {
		if ok {
			return true
		}
	}
	return false
}

func (h *MQTTHost) setConnected(broker string, ok bool) {
	h.mu.Lock()
	if h.connected == nil {
		h.connected = map[string]bool{}
	}
	before := false
	for _, v := range h.connected {
		before = before || v
	}
	h.connected[broker] = ok
	after := false
	for _, v := range h.connected {
		after = after || v
	}
	h.mu.Unlock()
	if before != after && h.OnStatus != nil {
		h.OnStatus(after)
	}
}

// Run connects to every broker until ctx is cancelled.
func (h *MQTTHost) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, b := range h.Brokers {
		wg.Add(1)
		go func(broker string) {
			defer wg.Done()
			h.runBroker(ctx, broker)
		}(b)
	}
	wg.Wait()
}

// maxSessions bounds the sessions kept per broker; past it, the one idle the
// longest is closed (never by opening order: that closed live phones).
const maxSessions = 16

func (h *MQTTHost) runBroker(ctx context.Context, broker string) {
	prefix := topicPrefix(h.Keys.RoomID)
	presence := prefix + "/presence"
	// The same client id at each reconnection: the broker drops the old
	// connection at once, so its last will ("0") cannot land after our "1".
	sum := fnv.New32a()
	_, _ = sum.Write([]byte(broker))
	clientID := fmt.Sprintf("lmh-%.12s-%08x", h.Keys.RoomID, sum.Sum32())
	retry := 3 * time.Second
	logged := false
	for ctx.Err() == nil {
		c, err := mqtt.Dial(ctx, mqtt.Options{
			URL:         broker,
			ClientID:    clientID,
			KeepAlive:   30 * time.Second,
			WillTopic:   presence,
			WillPayload: []byte("0"),
			WillRetain:  true,
		})
		if err != nil {
			if !logged {
				log.Printf("[Remote] Broker %s unreachable: %v", broker, err)
				logged = true
			}
			sleep(ctx, retry)
			retry = min(retry*2, 2*time.Minute)
			continue
		}
		logged = false
		retry = 3 * time.Second
		if err := c.Subscribe(prefix + "/host"); err != nil {
			c.Close()
			continue
		}
		// Watch our own presence: a stale "0" (an old connection's last
		// will) is corrected at once.
		_ = c.Subscribe(presence)
		_ = c.Publish(presence, []byte("1"), true)
		log.Printf("[Remote] Remote access ready through %s", broker)
		h.setConnected(broker, true)

		type entry struct {
			s    Session
			used time.Time
		}
		sessions := map[string]*entry{}
		var smu sync.Mutex
		closeSession := func(id string) {
			smu.Lock()
			e := sessions[id]
			delete(sessions, id)
			smu.Unlock()
			if e != nil {
				e.s.Close()
			}
		}
		open := func(id string, fresh bool) Session {
			smu.Lock()
			defer smu.Unlock()
			if e := sessions[id]; e != nil {
				if !fresh && e.s.Alive() {
					e.used = time.Now()
					return e.s
				}
				delete(sessions, id)
				go e.s.Close()
			}
			if len(sessions) >= maxSessions {
				idle := ""
				for k, e := range sessions {
					if idle == "" || e.used.Before(sessions[idle].used) {
						idle = k
					}
				}
				go sessions[idle].s.Close()
				delete(sessions, idle)
			}
			topic := prefix + "/c/" + id
			s := h.NewSession(id, func(data []byte) error {
				return c.Publish(topic, []byte(h.Keys.Seal(data)), false)
			})
			sessions[id] = &entry{s, time.Now()}
			return s
		}

		// On shutdown, mark the PC offline before leaving (the last will
		// would only fire after the keepalive).
		runCtx, stopRun := context.WithCancel(context.Background())
		go func() {
			select {
			case <-ctx.Done():
				_ = c.Publish(presence, []byte("0"), true)
				c.Close()
			case <-runCtx.Done():
			}
		}()
		err = c.Run(runCtx, func(m mqtt.Message) {
			if m.Topic == presence {
				if string(m.Payload) == "0" && ctx.Err() == nil {
					_ = c.Publish(presence, []byte("1"), true)
				}
				return
			}
			if m.Retained {
				// Frames are never retained by phones: someone replaying.
				return
			}
			var f frame
			if json.Unmarshal(m.Payload, &f) != nil || !validID(f.C) {
				return
			}
			switch f.T {
			case "open":
				open(f.C, true)
			case "msg":
				plain, err := h.Keys.Open(f.D)
				if err != nil {
					return
				}
				open(f.C, false).Deliver(plain)
			case "close":
				closeSession(f.C)
			}
		})

		stopRun()
		smu.Lock()
		for _, e := range sessions {
			go e.s.Close()
		}
		smu.Unlock()
		h.setConnected(broker, false)
		if ctx.Err() != nil {
			return
		}
		c.Close()
		log.Printf("[Remote] Lost broker %s (%v), reconnecting", broker, err)
		sleep(ctx, 2*time.Second)
	}
}
