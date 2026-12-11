package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/tannenovitch13/lol-mobil/internal/lcu"
)

const readyCheckURI = "/lol-matchmaking/v1/ready-check"

// answerReadyCheck accepts or declines the match found, like the client
// (POST /lol-matchmaking/v1/ready-check/accept), then checks that the
// client took it: it sometimes answers 500 ("Failed to indicate team
// builder ready check readiness") and takes the next try. It returns the
// player's response the client ends with.
func (s *Server) answerReadyCheck(ctx context.Context, action string) (string, error) {
	want := map[string]string{"accept": "Accepted", "decline": "Declined"}[action]
	if want == "" {
		return "", fmt.Errorf("unknown action %q", action)
	}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		cl := s.LCU.Client()
		if cl == nil {
			return "", errText("Client League non connecté")
		}
		state, response := readyCheckState(ctx, cl)
		if state != "" && state != "InProgress" {
			if response == want {
				return response, nil
			}
			return response, errText("La partie trouvée n'est plus proposée")
		}
		if response == want {
			return response, nil
		}
		resp, err := cl.Do(ctx, http.MethodPost, readyCheckURI+"/"+action, nil)
		switch {
		case err != nil:
			lastErr = err
		case resp.Status >= 300:
			lastErr = fmt.Errorf("le client a répondu HTTP %d%s", resp.Status, lcuMessage(resp.Body))
		default:
			lastErr = nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	if cl := s.LCU.Client(); cl != nil {
		if _, response := readyCheckState(ctx, cl); response == want {
			return response, nil
		}
	}
	if lastErr == nil {
		lastErr = errText("Le client n'a pas pris la réponse")
	}
	return "", lastErr
}

func readyCheckState(ctx context.Context, cl *lcu.Client) (state, response string) {
	resp, err := cl.Do(ctx, http.MethodGet, readyCheckURI, nil)
	if err != nil || resp.Status != http.StatusOK {
		return "", ""
	}
	var rc struct {
		State          string `json:"state"`
		PlayerResponse string `json:"playerResponse"`
	}
	_ = json.Unmarshal(resp.Body, &rc)
	return rc.State, rc.PlayerResponse
}

// lcuMessage is ": <message>" from an LCU error body, or "".
func lcuMessage(body json.RawMessage) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && e.Message != "" {
		if len(e.Message) > 160 {
			e.Message = e.Message[:160] + "…"
		}
		return " : " + e.Message
	}
	return ""
}

// handleReadyCheck answers the match found for the phone: checked and
// retried here, next to the client, in one round trip for the phone.
func (c *client) handleReadyCheck(msg inbound) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	response, err := c.s.answerReadyCheck(ctx, msg.Action)
	body := mustJSON(map[string]any{"playerResponse": response})
	if err != nil {
		c.respond(msg.ID, 502, body, err.Error())
		return
	}
	c.respond(msg.ID, 200, body, "")
}
