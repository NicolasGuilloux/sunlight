package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Cancel makes the fake Steam store a provider.Canceller: 620 can be
// cancelled after an install request, nothing else.
func (f *fakeStore) Cancel(_ context.Context, id string) (provider.Download, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, x := range f.installed {
		if x == id {
			f.installed = append(f.installed[:i], f.installed[i+1:]...)
			g := f.games[id]
			f.broker.Publish(events.InstallCancelled, events.GameRef{Provider: "steam", ID: id, Name: g.Name})
			return provider.Download{Provider: "steam", ID: id, Name: g.Name, State: provider.StateNotInstalled}, nil
		}
	}
	return provider.Download{}, provider.ErrNotDownloading
}

func TestCancelAndDownloadControl(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)

	_, body := e.do(t, "GET", "/v1/providers", tok, "")
	caps := body["providers"].([]any)[0].(map[string]any)["capabilities"].(map[string]any)
	emu := body["providers"].([]any)[1].(map[string]any)["capabilities"].(map[string]any)
	if caps["cancel"] != true || caps["pause"] != false || caps["update"] != false || caps["install_library"] != false {
		t.Errorf("steam capabilities %v", caps)
	}
	if emu["cancel"] != false {
		t.Errorf("emu capabilities %v", emu)
	}

	if code, body := e.do(t, "POST", "/v1/games/steam/620/cancel", tok, ""); code != http.StatusConflict || errCode(body) != "not_downloading" {
		t.Errorf("cancel without install: %d %v", code, body)
	}
	if code, _ := e.do(t, "POST", "/v1/games/steam/620/install", tok, ""); code != http.StatusAccepted {
		t.Fatal("install")
	}
	evs, stop := e.broker.Subscribe(10)
	defer stop()
	code, body := e.do(t, "POST", "/v1/games/steam/620/cancel", tok, "")
	if code != http.StatusAccepted || body["state"] != "not_installed" || body["name"] != "Portal 2" {
		t.Errorf("cancel: %d %v", code, body)
	}
	if ev := <-evs; ev.Type != events.InstallCancelled {
		t.Errorf("event %v", ev)
	}

	for path, want := range map[string]struct {
		code int
		err  string
	}{
		"/v1/games/emu/zelda/cancel":  {501, "not_supported"},
		"/v1/games/steam/620/pause":   {501, "not_supported"},
		"/v1/games/steam/620/resume":  {501, "not_supported"},
		"/v1/games/steam/620/update":  {501, "not_supported"},
		"/v1/games/gog/1/cancel":      {404, "unknown_provider"},
		"/v1/games/emu/zelda/install": {501, "not_supported"},
	} {
		if code, body := e.do(t, "POST", path, tok, ""); code != want.code || errCode(body) != want.err {
			t.Errorf("%s: %d %v, want %d %s", path, code, body, want.code, want.err)
		}
	}
	// Installing into a library needs the capability.
	if code, body := e.do(t, "POST", "/v1/games/steam/620/install", tok, `{"library":"/games"}`); code != 501 || errCode(body) != "not_supported" {
		t.Errorf("install into library: %d %v", code, body)
	}
	if code, _ := e.do(t, "POST", "/v1/games/steam/620/install", tok, `{}`); code != http.StatusAccepted {
		t.Errorf("install with empty body: %d", code)
	}
	if code, _ := e.do(t, "POST", "/v1/games/steam/620/install", tok, `{`); code != http.StatusBadRequest {
		t.Errorf("install with bad body: %d", code)
	}
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}
