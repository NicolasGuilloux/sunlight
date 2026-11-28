package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
)

func TestLaunchOptions(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)

	code, body := e.do(t, "POST", "/v1/games/steam/570/launch", tok, `{"timeout_seconds": 30}`)
	if code != http.StatusAccepted {
		t.Fatalf("launch: %d %v", code, body)
	}
	pending := body["pending"].(map[string]any)
	req, _ := time.Parse(time.RFC3339Nano, pending["requested_at"].(string))
	exp, _ := time.Parse(time.RFC3339Nano, pending["expires_at"].(string))
	if d := exp.Sub(req); d != 30*time.Second {
		t.Errorf("timeout_seconds: request waits %v", d)
	}
	if running, ok := body["running"].([]any); !ok || len(running) != 0 {
		t.Errorf("running: %v", body["running"])
	}
	// Bounds.
	_, body = e.do(t, "POST", "/v1/games/steam/570/launch", tok, `{"timeout_seconds": 1}`)
	pending = body["pending"].(map[string]any)
	req, _ = time.Parse(time.RFC3339Nano, pending["requested_at"].(string))
	exp, _ = time.Parse(time.RFC3339Nano, pending["expires_at"].(string))
	if d := exp.Sub(req); d != 10*time.Second {
		t.Errorf("minimum wait: %v", d)
	}
	if code, _ := e.do(t, "POST", "/v1/games/steam/570/launch", tok, `{"timeout_seconds": "x"}`); code != http.StatusBadRequest {
		t.Errorf("bad body: %d", code)
	}

	evs, stop := e.broker.Subscribe(10)
	defer stop()
	if code, body := e.do(t, "DELETE", "/v1/games/steam/620/launch", tok, ""); code != http.StatusConflict || errCode(body) != "not_pending" {
		t.Errorf("cancel another game's launch: %d %v", code, body)
	}
	code, body = e.do(t, "DELETE", "/v1/games/steam/570/launch", tok, "")
	if code != 200 || body["pending"].(map[string]any)["game_id"] != "570" {
		t.Errorf("cancel launch: %d %v", code, body)
	}
	if ev := <-evs; ev.Type != events.LaunchCancelled {
		t.Errorf("event %v", ev)
	}
	if _, body := e.do(t, "GET", "/v1/sessions", tok, ""); body["pending"] != nil {
		t.Errorf("pending after cancel: %v", body)
	}
	if code, _ := e.do(t, "DELETE", "/v1/games/steam/570/launch", tok, ""); code != http.StatusConflict {
		t.Errorf("second cancel: %d", code)
	}
}
