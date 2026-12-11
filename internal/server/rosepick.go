package server

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/tannenovitch13/lol-mobil/internal/rose"
)

// Choosing the skin Rose injects, from the phone, with nothing installed in
// the League client.
//
// Rose's bridge takes {"type":"chroma-selection"} with a skin or chroma id
// (Rose's own chroma wheel sends the skin's id for "Default") and injects
// that id when the game starts, owned or not: Rose selects owned skins in
// the client itself and forces the base skin under unowned ones. Rose
// answers with "chroma-state" and no "skin-state", so its in-client skin
// monitor does not send the carousel's skin back over the choice (it does
// for a {"skin": name} hover, which is why that one cannot be used).
//
// Rose forgets the choice when the champion gets locked (it then replays
// the carousel's skin) and when it restarts: the companion keeps the phone's
// choice for the champion select and sends it again then. A skin reported
// later from the client's carousel means the player changed it on the PC:
// the PC wins.

type rosePick struct {
	championID  int64
	skinID      int64 // what Rose injects: the skin, or a chroma of it
	baseSkinID  int64
	skinName    string
	hasChromas  bool
	assertUntil time.Time // re-send if Rose reports another skin before this
}

type rosePicker struct {
	mu      sync.Mutex
	pick    *rosePick
	waiters map[chan int64]struct{}
}

func (p *rosePicker) current() *rosePick {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pick
}

func (p *rosePicker) set(pick *rosePick) {
	p.mu.Lock()
	p.pick = pick
	p.mu.Unlock()
}

func (p *rosePicker) clear(why string) {
	p.mu.Lock()
	had := p.pick != nil
	p.pick = nil
	p.mu.Unlock()
	if had {
		log.Printf("[Rose] Phone skin choice dropped: %s", why)
	}
}

// assert keeps re-sending the choice when Rose reports another skin until d
// from now.
func (p *rosePicker) assert(pick *rosePick, d time.Duration) {
	p.mu.Lock()
	if until := time.Now().Add(d); until.After(pick.assertUntil) {
		pick.assertUntil = until
	}
	p.mu.Unlock()
}

func (p *rosePicker) wait() chan int64 {
	ch := make(chan int64, 4)
	p.mu.Lock()
	if p.waiters == nil {
		p.waiters = map[chan int64]struct{}{}
	}
	p.waiters[ch] = struct{}{}
	p.mu.Unlock()
	return ch
}

func (p *rosePicker) unwait(ch chan int64) {
	p.mu.Lock()
	delete(p.waiters, ch)
	p.mu.Unlock()
}

func (p *rosePicker) notify(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for ch := range p.waiters {
		select {
		case ch <- id:
		default:
		}
	}
}

func chromaSelection(pick *rosePick, id int64, name string) map[string]any {
	return map[string]any{
		"type":       "chroma-selection",
		"skinId":     id,
		"chromaId":   id,
		"chromaName": name,
		"championId": pick.championID,
		"baseSkinId": pick.baseSkinID,
		"timestamp":  time.Now().UnixMilli(),
	}
}

// roseSelect makes Rose inject skinID: a skin, or a chroma of baseSkinID.
// It reports whether Rose confirmed before ctx ends.
func (s *Server) roseSelect(ctx context.Context, championID, skinID, baseSkinID int64, skinName string, hasChromas bool) (bool, error) {
	if baseSkinID == 0 {
		baseSkinID = skinID
	}
	if championID <= 0 || skinID/1000 != championID || baseSkinID/1000 != championID {
		return false, errText("Ce skin n'appartient pas à ton champion")
	}
	pick := &rosePick{
		championID: championID, skinID: skinID, baseSkinID: baseSkinID,
		skinName: skinName, hasChromas: hasChromas,
		assertUntil: time.Now().Add(3 * time.Second),
	}
	s.picker.set(pick)
	return s.sendPick(ctx, pick, true)
}

// sendPick sends a choice to Rose; with wait, until Rose confirms it.
func (s *Server) sendPick(ctx context.Context, pick *rosePick, wait bool) (bool, error) {
	if pick.skinID != pick.baseSkinID {
		// Rose's skin forms compare a chroma with its current skin: the
		// skin goes first.
		if err := s.Rose.Send(chromaSelection(pick, pick.baseSkinID, pick.skinName)); err != nil {
			return false, err
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	ch := s.picker.wait()
	defer s.picker.unwait(ch)
	if err := s.Rose.Send(chromaSelection(pick, pick.skinID, pick.skinName)); err != nil {
		return false, err
	}
	if !wait {
		return false, nil
	}
	timeout := time.NewTimer(2500 * time.Millisecond)
	defer timeout.Stop()
	for {
		select {
		case id := <-ch:
			if id == pick.skinID {
				s.showPick(pick)
				return true, nil
			}
		case <-timeout.C:
			return false, nil
		case <-ctx.Done():
			return false, nil
		}
	}
}

// showPick tells the phones what Rose will inject: Rose itself only reports
// the carousel's skin.
func (s *Server) showPick(pick *rosePick) {
	if s.picker.current() != pick {
		return
	}
	s.Rose.Local("skin-state", map[string]any{
		"type": "skin-state", "skinName": pick.skinName, "skinId": pick.baseSkinID,
		"championId": pick.championID, "hasChromas": pick.hasChromas, "source": "phone",
	})
}

// resendPick sends the current choice again, unless it changed meanwhile.
// (Sending the same id again changes nothing in Rose.)
func (s *Server) resendPick(pick *rosePick, why string) {
	if s.picker.current() != pick || !s.Rose.Connected() {
		return
	}
	log.Printf("[Rose] Phone skin choice sent again (%s): %d", why, pick.skinID)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if ok, _ := s.sendPick(ctx, pick, true); !ok {
		log.Printf("[Rose] Rose did not confirm skin %d", pick.skinID)
	}
}

func (s *Server) resendLater(pick *rosePick, why string, delays ...time.Duration) {
	for _, d := range delays {
		time.AfterFunc(d, func() { s.resendPick(pick, why) })
	}
}

// roseEvent follows Rose's broadcasts for the phone's choice.
func (s *Server) roseEvent(msgType string, raw json.RawMessage) {
	var m struct {
		Locked           *bool  `json:"locked"`
		Phase            string `json:"phase"`
		SkinID           int64  `json:"skinId"`
		SelectedChromaID *int64 `json:"selectedChromaId"`
		Source           string `json:"source"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	switch msgType {
	case "chroma-state":
		if m.SelectedChromaID != nil {
			s.picker.notify(*m.SelectedChromaID)
		}
	case "champion-locked":
		if m.Locked == nil {
			return
		}
		if !*m.Locked {
			s.picker.clear("new champion select")
			return
		}
		// Rose resets its choice on lock and replays the carousel's skin.
		if pick := s.picker.current(); pick != nil {
			s.picker.assert(pick, 5*time.Second)
			go s.resendLater(pick, "champion locked", 500*time.Millisecond, 2*time.Second)
		}
	case "phase-change":
		if rose.EndsGame(m.Phase) {
			s.picker.clear("game over")
		}
	case "skin-state":
		pick := s.picker.current()
		if pick == nil || m.Source == "phone" || m.SkinID <= 0 {
			return
		}
		if m.SkinID/1000 != pick.championID {
			s.picker.clear("champion changed")
			return
		}
		s.picker.mu.Lock()
		asserting := time.Now().Before(pick.assertUntil)
		s.picker.mu.Unlock()
		switch {
		case asserting && m.SkinID != pick.skinID:
			// A replay of the carousel right after the choice, a lock or a
			// restart: the phone's choice stands.
			go s.resendPick(pick, "Rose reported the carousel's skin")
		case !asserting && m.SkinID != pick.baseSkinID:
			// The player picked another skin in the client.
			s.picker.clear("skin changed in the client")
		case !asserting && m.SkinID != pick.skinID:
			// Same skin, but Rose dropped the chroma.
			go s.resendPick(pick, "chroma lost")
		}
	}
}

// OnRoseStatus follows Rose's bridge connection: a restarted Rose forgot
// the choice.
func (s *Server) OnRoseStatus(connected bool) {
	if connected {
		if pick := s.picker.current(); pick != nil {
			s.picker.assert(pick, 6*time.Second)
			go s.resendLater(pick, "Rose restarted", 1500*time.Millisecond)
		}
	}
	s.BroadcastStatus()
}

// moveCarousel also shows an unowned choice in the client's carousel when
// the LolMobil-Remote plugin is there (Rose's own overlay follows the
// carousel). Optional: Rose injects the choice either way.
func (s *Server) moveCarousel(msg inbound) {
	if connected, _ := s.Plugin.Connected(); !connected {
		return
	}
	pick := s.picker.current()
	if pick == nil || pick.skinID != msg.SkinID {
		return
	}
	// The carousel walks through other skins on its way.
	s.picker.assert(pick, 20*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	_, err := s.Plugin.Call(ctx, map[string]any{
		"type": "select-skin", "skinId": msg.SkinID, "championId": msg.ChampionID,
		"name": msg.Name, "tilePath": msg.TilePath, "index": msg.Index, "owned": msg.Owned,
	})
	if err != nil {
		log.Printf("[Plugin] Carousel not moved: %v", err)
	}
	s.picker.mu.Lock()
	pick.assertUntil = time.Now().Add(2 * time.Second)
	s.picker.mu.Unlock()
	s.resendLater(pick, "carousel moved", 400*time.Millisecond)
}

type errText string

func (e errText) Error() string { return string(e) }
