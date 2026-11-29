package api

import (
	"net/http"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/shortcuts"
)

func newShortcutEnv(t *testing.T) *testEnv {
	return newEnvWith(t, func(s *Server) {
		if err := s.Providers.Add(shortcuts.New(shortcuts.Config{Language: "fr", SteamCmd: "steam"})); err != nil {
			t.Fatal(err)
		}
	})
}

func gameKeys(body map[string]any, key string) []string {
	var out []string
	list, _ := body[key].([]any)
	for _, g := range list {
		m := g.(map[string]any)
		out = append(out, m["provider"].(string)+"/"+m["id"].(string)+":"+m["kind"].(string))
	}
	return out
}

func TestShortcutsAPI(t *testing.T) {
	e := newShortcutEnv(t)
	tok := e.pair(t)

	if _, body := e.do(t, "GET", "/v1/info", "", ""); !contains(body["features"].([]any), "shortcuts") {
		t.Errorf("features %v", body["features"])
	}

	// Games only by default.
	code, body := e.do(t, "GET", "/v1/games", tok, "")
	if got := gameKeys(body, "games"); code != 200 || len(got) != 3 || body["total"].(float64) != 3 {
		t.Fatalf("default list: %d %v", code, got)
	}
	for _, k := range gameKeys(body, "games") {
		if k[len(k)-5:] != ":game" {
			t.Errorf("kind of %s", k)
		}
	}
	_, body = e.do(t, "GET", "/v1/games?kind=shortcut", tok, "")
	if got := gameKeys(body, "games"); len(got) != 2 || got[0] != "system/desktop:shortcut" || got[1] != "system/steam-bigpicture:shortcut" {
		t.Errorf("kind=shortcut: %v", got)
	}
	_, body = e.do(t, "GET", "/v1/games?kind=all", tok, "")
	if got := gameKeys(body, "games"); len(got) != 5 {
		t.Errorf("kind=all: %v", got)
	}
	if code, body := e.do(t, "GET", "/v1/games?kind=app", tok, ""); code != http.StatusBadRequest {
		t.Errorf("bad kind: %d %v", code, body)
	}
	_, body = e.do(t, "GET", "/v1/categories", tok, "")
	if cats := body["categories"].([]any); len(cats) == 0 {
		t.Errorf("categories %v", body)
	}

	code, body = e.do(t, "GET", "/v1/shortcuts", tok, "")
	if got := gameKeys(body, "shortcuts"); code != 200 || len(got) != 2 {
		t.Fatalf("/v1/shortcuts: %d %v", code, body)
	}
	desk := body["shortcuts"].([]any)[0].(map[string]any)
	if desk["name"] != "Bureau" || desk["installed"] != true {
		t.Errorf("desktop %v", desk)
	}
	if code, _ := e.do(t, "GET", "/v1/shortcuts", "", ""); code != http.StatusUnauthorized {
		t.Errorf("unauthenticated /v1/shortcuts: %d", code)
	}

	code, body = e.do(t, "GET", "/v1/games/system/steam-bigpicture", tok, "")
	if code != 200 || body["kind"] != "shortcut" || body["name"] != "Steam Big Picture" {
		t.Errorf("game endpoint: %d %v", code, body)
	}

	_, body = e.do(t, "GET", "/v1/providers", tok, "")
	for _, p := range body["providers"].([]any) {
		m := p.(map[string]any)
		if m["id"] != "system" {
			continue
		}
		c := m["capabilities"].(map[string]any)
		for k, v := range c {
			if want := k == "launch" || k == "stop"; v != want {
				t.Errorf("system capability %s = %v", k, v)
			}
		}
	}

	// Launch answers like a game, with the Sunshine app.
	code, body = e.do(t, "POST", "/v1/games/system/steam-bigpicture/launch", tok, "")
	if code != http.StatusAccepted || body["sunshine_app"] != "Sunlight" {
		t.Fatalf("launch: %d %v", code, body)
	}
	if p := body["pending"].(map[string]any); p["provider"] != "system" || p["name"] != "Steam Big Picture" {
		t.Errorf("pending %v", p)
	}
	if code, _ := e.do(t, "POST", "/v1/games/system/nope/launch", tok, ""); code != http.StatusNotFound {
		t.Errorf("unknown shortcut launch: %d", code)
	}
	if code, body := e.do(t, "POST", "/v1/games/system/desktop/stop", tok, ""); code != http.StatusConflict {
		t.Errorf("stop with nothing running: %d %v", code, body)
	}
}
