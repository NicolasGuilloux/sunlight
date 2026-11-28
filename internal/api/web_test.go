package api

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/web"
)

func newWebEnv(t *testing.T) (*testEnv, *web.Auth) {
	e := newEnv(t)
	wa, err := web.Open(filepath.Join(t.TempDir(), "web.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := wa.SetPassword("correct horse"); err != nil {
		t.Fatal(err)
	}
	e.server.Web = wa
	e.server.Logs = func() []string { return []string{"level=INFO msg=hello"} }
	e.server.Settings = func() any { return map[string]any{"steam_api_key": "set"} }
	e.rebuild(t)
	return e, wa
}

// login returns the session cookie and CSRF token.
func webLogin(t *testing.T, e *testEnv) (string, string) {
	t.Helper()
	resp, err := http.Post(e.srv.URL+"/v1/web/login", "application/json", strings.NewReader(`{"password":"correct horse"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var cookie string
	for _, c := range resp.Cookies() {
		if c.Name == web.CookieName {
			cookie = c.Value
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
				t.Errorf("cookie flags %+v", c)
			}
		}
	}
	var body map[string]any
	decodeResp(t, resp, &body)
	if resp.StatusCode != 200 || cookie == "" || body["csrf"] == nil {
		t.Fatalf("login: %d %v", resp.StatusCode, body)
	}
	return cookie, body["csrf"].(string)
}

func TestWebUI(t *testing.T) {
	e, _ := newWebEnv(t)
	resp, err := http.Get(e.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("index: %d %v", resp.StatusCode, resp.Header)
	}
	if code, _ := e.do(t, "POST", "/v1/web/login", "", `{"password":"nope"}`); code != http.StatusUnauthorized {
		t.Errorf("bad password: %d", code)
	}
	cookie, csrf := webLogin(t, e)
	ck := "sunlight_session=" + cookie

	// A web session reads everything a device can, plus the management API.
	for _, path := range []string{"/v1/games", "/v1/web/session", "/v1/manage/pairings", "/v1/manage/clients", "/v1/manage/logs", "/v1/manage/settings"} {
		if code, body := e.do(t, "GET", path, "", "", "Cookie", ck); code != 200 {
			t.Errorf("%s: %d %v", path, code, body)
		}
	}
	if _, body := e.do(t, "GET", "/v1/manage/logs", "", "", "Cookie", ck); len(body["lines"].([]any)) != 1 {
		t.Errorf("logs %v", body)
	}
	// Unsafe requests need the CSRF header.
	if code, _ := e.do(t, "POST", "/v1/games/steam/570/launch", "", "", "Cookie", ck); code != http.StatusUnauthorized {
		t.Errorf("launch without csrf: %d", code)
	}
	if code, body := e.do(t, "POST", "/v1/games/steam/570/launch", "", "", "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusAccepted {
		t.Errorf("launch with csrf: %d %v", code, body)
	} else if body["pending"].(map[string]any)["client"] == "" {
		t.Error("launch not attributed")
	}

	// Approve a pairing from the web UI.
	if code, _ := e.do(t, "POST", "/v1/pair", "", `{"name":"iPad","pin":"1234"}`); code != http.StatusAccepted {
		t.Fatal("pair request")
	}
	_, body := e.do(t, "GET", "/v1/manage/pairings", "", "", "Cookie", ck)
	id := body["pairings"].([]any)[0].(map[string]any)["id"].(string)
	if code, _ := e.do(t, "POST", "/v1/manage/pairings/approve", "", `{"pin":"9999","id":"`+id+`"}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusNotFound {
		t.Errorf("wrong PIN approved: %d", code)
	}
	if code, _ := e.do(t, "POST", "/v1/manage/pairings/approve", "", `{"pin":"1234","id":"`+id+`"}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != 200 {
		t.Errorf("approve: %d", code)
	}
	_, body = e.do(t, "GET", "/v1/manage/clients", "", "", "Cookie", ck)
	if len(body["clients"].([]any)) != 1 {
		t.Errorf("clients %v", body)
	}

	// A paired device cannot use the management API.
	tok := e.pair(t)
	if code, _ := e.do(t, "GET", "/v1/manage/clients", tok, ""); code != http.StatusUnauthorized {
		t.Errorf("device on manage API: %d", code)
	}

	// Password change from the UI ends the session.
	if code, _ := e.do(t, "POST", "/v1/web/password", "", `{"current":"nope","new":"battery staple"}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusForbidden {
		t.Errorf("wrong current password: %d", code)
	}
	if code, _ := e.do(t, "POST", "/v1/web/password", "", `{"current":"correct horse","new":"battery staple"}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusNoContent {
		t.Errorf("password change: %d", code)
	}
	if code, _ := e.do(t, "GET", "/v1/web/session", "", "", "Cookie", ck); code != http.StatusUnauthorized {
		t.Errorf("session survived the password change: %d", code)
	}
}

func TestAdminWebPassword(t *testing.T) {
	e, wa := newWebEnv(t)
	code, body := e.do(t, "POST", "/v1/admin/web/password", "", `{}`, "X-Sunlight-Admin", e.admin)
	if code != 200 || body["password"] == nil || !wa.Matches(body["password"].(string)) {
		t.Fatalf("reset: %d %v", code, body)
	}
	code, body = e.do(t, "POST", "/v1/admin/web/password", "", `{"password":"my own password"}`, "X-Sunlight-Admin", e.admin)
	if code != 200 || body["password"] != nil || !wa.Matches("my own password") {
		t.Fatalf("set: %d %v", code, body)
	}
}

func TestWebDisabled(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/", "/v1/web/session", "/v1/manage/clients"} {
		if code, _ := e.do(t, "GET", path, "", ""); code != http.StatusNotFound {
			t.Errorf("%s without web UI: %d", path, code)
		}
	}
}
