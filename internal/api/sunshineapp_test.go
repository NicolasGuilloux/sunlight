package api

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
)

func TestSunshineApp(t *testing.T) {
	e, _ := newWebEnv(t)
	file := filepath.Join(t.TempDir(), "apps.json")
	os.WriteFile(file, []byte(`{"env":{},"apps":[{"name":"Desktop"}]}`), 0o644)
	e.server.Launcher = &sunshine.Launcher{File: file, Name: "Sunlight", Exe: "/opt/sunlight"}
	e.rebuild(t)
	ck, csrf := webLogin(t, e)
	ck = "sunlight_session=" + ck

	_, body := e.do(t, "GET", "/v1/manage/sunshine/app", "", "", "Cookie", ck)
	if body["status"] != sunshine.AppMissing || body["writable"] != true {
		t.Fatalf("status %v", body)
	}
	// A launch still queues, but says the app is missing.
	if code, body := e.do(t, "POST", "/v1/games/steam/570/launch", "", "", "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusAccepted || body["sunshine_app_status"] != sunshine.AppMissing {
		t.Errorf("launch %d %v", code, body)
	}
	if code, _ := e.do(t, "POST", "/v1/manage/sunshine/app", "", "", "Cookie", ck); code != http.StatusForbidden && code != http.StatusUnauthorized {
		t.Errorf("add without csrf: %d", code)
	}
	code, body := e.do(t, "POST", "/v1/manage/sunshine/app", "", "", "Cookie", ck, "X-Sunlight-CSRF", csrf)
	if code != 200 || body["check"].(map[string]any)["status"] != sunshine.AppOK || body["backup"] == "" || body["restart_needed"] != true {
		t.Fatalf("add %d %v", code, body)
	}
	if code, body := e.do(t, "POST", "/v1/games/steam/570/launch", "", "", "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusAccepted || body["sunshine_app_status"] != nil {
		t.Errorf("launch after add %d %v", code, body)
	}
}
