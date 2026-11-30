package api

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
)

// fakeSunshine serves /serverinfo on 127.0.0.1 and writes a sunshine.conf
// with its port.
func fakeSunshine(t *testing.T) *sunshine.Health {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><root status_code="200"><currentgame>0</currentgame><state>SUNSHINE_SERVER_FREE</state></root>`))
	}))
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	conf := filepath.Join(dir, "sunshine.conf")
	os.WriteFile(conf, []byte("port = "+strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "sunshine.log"), []byte("[2026-11-30 10:00:00.000]: Info: CLIENT DISCONNECTED\n"), 0o644)
	return &sunshine.Health{ConfigDir: dir, ConfigFile: conf, BackTimeout: 5 * time.Second}
}

func TestSunshineAPI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh restart command")
	}
	// Without Sunshine: 501, no feature.
	e := newEnv(t)
	tok := e.pair(t)
	if code, body := e.do(t, "GET", "/v1/sunshine", tok, ""); code != 501 || errCode(body) != "not_supported" {
		t.Errorf("no sunshine: %d %v", code, body)
	}
	if _, info := e.do(t, "GET", "/v1/info", "", ""); slices.Contains(features(info), FeatureSunshineRestart) {
		t.Error("feature without Sunshine")
	}

	var h *sunshine.Health
	e = newEnvWith(t, func(s *Server) {
		h = fakeSunshine(t)
		h.Events = s.Events
		h.Restarter = sunshine.CommandRestarter{Cmd: "sleep 0.3"}
		s.SunshineHealth = h
	})
	tok = e.pair(t)
	if _, info := e.do(t, "GET", "/v1/info", "", ""); !slices.Contains(features(info), FeatureSunshineRestart) {
		t.Errorf("features %v", info["features"])
	}
	if code, _ := e.do(t, "GET", "/v1/sunshine", "", ""); code != 401 {
		t.Errorf("no token: %d", code)
	}
	code, body := e.do(t, "GET", "/v1/sunshine?lang=fr", tok, "")
	if code != 200 || body["state"] != "ok" || body["reason"] != "Sunshine fonctionne." || body["reason_code"] != "ok" || body["can_restart"] != true || body["busy_code"] != nil {
		t.Fatalf("status: %d %v", code, body)
	}

	// Busy: 409 with a localized message and the code.
	h.Busy = func() i18n.Text { return i18n.New(i18n.BusyGameRunning, "Hades") }
	code, body = e.do(t, "POST", "/v1/sunshine/restart", tok, "", "Accept-Language", "fr-FR")
	if code != 409 || errCode(body) != "sunshine_busy" || body["error"].(map[string]any)["message"] != "Hades est en cours" || body["error"].(map[string]any)["busy_code"] != "game_running" {
		t.Errorf("busy: %d %v", code, body)
	}
	if _, st := e.do(t, "GET", "/v1/sunshine", tok, ""); st["can_restart"] != false || st["busy_code"] != "game_running" || st["busy_reason"] != "Hades is running" {
		t.Errorf("busy status %v", st)
	}
	h.Busy = nil

	ch, cancel := e.broker.Subscribe(16)
	defer cancel()
	if code, body := e.do(t, "POST", "/v1/sunshine/restart", tok, ""); code != 202 || body["state"] != "restarting" {
		t.Fatalf("restart: %d %v", code, body)
	}
	if code, body := e.do(t, "POST", "/v1/sunshine/restart", tok, ""); code != 409 || errCode(body) != "sunshine_restarting" {
		t.Errorf("second restart: %d %v", code, body)
	}
	timeout := time.After(10 * time.Second)
	sawRestarting := false
	for done := false; !done; {
		select {
		case ev := <-ch:
			switch ev.Type {
			case events.SunshineStatus:
				if ev.Data.(sunshine.Status).State == sunshine.StateRestarting {
					sawRestarting = true
				}
			case events.SunshineRestarted:
				if !ev.Data.(sunshine.Restarted).OK {
					t.Errorf("restarted %+v", ev.Data)
				}
				done = true
			}
		case <-timeout:
			t.Fatal("no sunshine.restarted")
		}
	}
	if !sawRestarting {
		t.Error("no restarting status")
	}
	if _, st := e.do(t, "GET", "/v1/sunshine", tok, ""); st["state"] != "ok" {
		t.Errorf("after the restart %v", st)
	}

	// No restart method.
	h.Restarter = nil
	if code, body := e.do(t, "POST", "/v1/sunshine/restart", tok, ""); code != 501 || errCode(body) != "not_supported" {
		t.Errorf("no method: %d %v", code, body)
	}
	if _, st := e.do(t, "GET", "/v1/sunshine", tok, ""); st["can_restart"] != false || st["busy_code"] != "not_supported" {
		t.Errorf("no method status %v", st)
	}
}
