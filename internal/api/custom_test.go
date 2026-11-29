package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/custom"
	"github.com/NicolasGuilloux/sunlight/internal/mcp"
	"github.com/NicolasGuilloux/sunlight/internal/settings"
	"github.com/NicolasGuilloux/sunlight/internal/web"
)

func newCustomEnv(t *testing.T) (*testEnv, string) {
	e, _ := newWebEnv(t)
	m := &custom.Manager{Dir: filepath.Join(t.TempDir(), "providers"), Registry: e.server.Providers,
		Env: custom.Env{Log: discardLogger()}, Reserved: func(id string) bool { return id == "steam" || id == "emu" }}
	if err := m.Load(); err != nil {
		t.Fatal(err)
	}
	tokens, err := web.OpenTokens(filepath.Join(t.TempDir(), "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	e.server.Custom = m
	e.server.Tokens = tokens
	e.server.MCP = &mcp.Server{Backend: mcp.Backend{Registry: e.server.Providers, Custom: m, PublicGame: PublicGame}, Name: "sunlight"}
	e.rebuild(t)
	dir := t.TempDir()
	cover := filepath.Join(dir, "cover.png")
	os.WriteFile(cover, []byte("\x89PNG fake"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("secret"), 0o644)
	return e, dir
}

func TestCustomProviderEndpoints(t *testing.T) {
	e, dir := newCustomEnv(t)
	cookie, csrf := webLogin(t, e)
	ck := "sunlight_session=" + cookie
	device := e.pair(t)

	if code, _ := e.do(t, "GET", "/v1/manage/providers", device, ""); code != http.StatusUnauthorized {
		t.Errorf("device reached the provider management: %d", code)
	}
	code, body := e.do(t, "GET", "/v1/manage/providers", "", "", "Cookie", ck)
	if code != 200 || len(body["definitions"].([]any)) != 1 {
		t.Fatalf("list: %d %v", code, body)
	}

	// Add a game by hand, with a local cover and a text file as logo.
	game := `{"name":"Celeste","command":"celeste","artwork":{"portrait":"` + filepath.Join(dir, "cover.png") +
		`","portrait_clean":"` + filepath.Join(dir, "cover.png") + `","logo":"` + filepath.Join(dir, "notes.txt") + `"}}`
	if code, _ := e.do(t, "POST", "/v1/manage/providers/custom/games", "", game, "Cookie", ck); code != http.StatusUnauthorized {
		t.Errorf("no CSRF: %d", code)
	}
	code, body = e.do(t, "POST", "/v1/manage/providers/custom/games", "", game, "Cookie", ck, web.CSRFHeader, csrf)
	if code != 200 || body["id"] != "celeste" {
		t.Fatalf("add game: %d %v", code, body)
	}
	if code, _ := e.do(t, "POST", "/v1/manage/providers/custom/games", "", `{"name":"X","comand":"x"}`, "Cookie", ck, web.CSRFHeader, csrf); code != http.StatusBadRequest {
		t.Errorf("unknown field accepted: %d", code)
	}

	// Devices see it, with the artwork served by the API.
	code, body = e.do(t, "GET", "/v1/games/custom/celeste", device, "")
	art, _ := body["artwork"].(map[string]any)
	if code != 200 || art["portrait"] != "/v1/games/custom/celeste/artwork/portrait" ||
		art["portrait_clean"] != "/v1/games/custom/celeste/artwork/portrait_clean" || body["editable"] != true {
		t.Fatalf("game: %d %v", code, body)
	}
	for _, kind := range []string{"portrait", "portrait_clean"} {
		req, _ := http.NewRequest("GET", e.srv.URL+"/v1/games/custom/celeste/artwork/"+kind, nil)
		req.Header.Set("Authorization", "Bearer "+device)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
			t.Errorf("artwork %s: %d %s", kind, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	if code, _ := e.do(t, "GET", "/v1/games/custom/celeste/artwork/logo", device, ""); code != http.StatusNotFound {
		t.Errorf("non-image file served: %d", code)
	}
	if code, _ := e.do(t, "GET", "/v1/games/custom/celeste/artwork/portrait", "", ""); code != http.StatusUnauthorized {
		t.Errorf("artwork without auth: %d", code)
	}

	// Edit, read back, delete.
	code, body = e.do(t, "GET", "/v1/manage/providers/custom/games/celeste", "", "", "Cookie", ck)
	if code != 200 || body["command"] != "celeste" {
		t.Errorf("entry: %d %v", code, body)
	}
	if code, _ := e.do(t, "PUT", "/v1/manage/providers/custom/games/celeste", "", `{"name":"Celeste DX","command":"celeste"}`, "Cookie", ck, web.CSRFHeader, csrf); code != 200 {
		t.Errorf("edit: %d", code)
	}
	if code, _ := e.do(t, "DELETE", "/v1/manage/providers/custom/games/celeste", "", "", "Cookie", ck, web.CSRFHeader, csrf); code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}

	// Providers: preview, save, reserved ids, delete.
	def := `{"id":"retro","name":"Retro","command":"retroarch {path}","scan":[{"path":"` + dir + `","extensions":[".png"]}]}`
	code, body = e.do(t, "POST", "/v1/manage/providers/preview", "", def, "Cookie", ck, web.CSRFHeader, csrf)
	if code != 200 || len(body["games"].([]any)) != 1 {
		t.Fatalf("preview: %d %v", code, body)
	}
	if code, body := e.do(t, "PUT", "/v1/manage/providers/retro", "", def, "Cookie", ck, web.CSRFHeader, csrf); code != 200 {
		t.Fatalf("save: %d %v", code, body)
	}
	if code, _ := e.do(t, "GET", "/v1/games?provider=retro", device, ""); code != 200 {
		t.Errorf("games of the new provider: %d", code)
	}
	if code, _ := e.do(t, "PUT", "/v1/manage/providers/emu", "", `{"id":"emu","name":"x"}`, "Cookie", ck, web.CSRFHeader, csrf); code != http.StatusConflict {
		t.Errorf("built-in id: %d", code)
	}
	if code, body := e.do(t, "PUT", "/v1/manage/providers/bad", "", `{"id":"bad","name":"Bad","command":"{nope}"}`, "Cookie", ck, web.CSRFHeader, csrf); code != http.StatusBadRequest || !strings.Contains(body["error"].(map[string]any)["message"].(string), "nope") {
		t.Errorf("invalid: %d %v", code, body)
	}
	if code, _ := e.do(t, "DELETE", "/v1/manage/providers/retro", "", "", "Cookie", ck, web.CSRFHeader, csrf); code != http.StatusNoContent {
		t.Errorf("delete provider: %d", code)
	}
}

func TestMCPEndpoint(t *testing.T) {
	e, _ := newCustomEnv(t)
	cookie, csrf := webLogin(t, e)
	ck := "sunlight_session=" + cookie
	device := e.pair(t)
	ping := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

	if code, _ := e.do(t, "POST", "/mcp", "", ping); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	if code, _ := e.do(t, "POST", "/mcp", device, ping); code != http.StatusUnauthorized {
		t.Errorf("device token accepted on /mcp: %d", code)
	}
	code, body := e.do(t, "POST", "/v1/manage/mcp-tokens", "", `{"name":"Claude"}`, "Cookie", ck, web.CSRFHeader, csrf)
	if code != http.StatusCreated {
		t.Fatalf("create token: %d %v", code, body)
	}
	secret := body["secret"].(string)
	id := body["token"].(map[string]any)["id"].(string)
	code, body = e.do(t, "POST", "/mcp", secret, ping)
	if code != 200 || body["result"] == nil {
		t.Fatalf("mcp: %d %v", code, body)
	}
	code, body = e.do(t, "GET", "/v1/manage/mcp-tokens", "", "", "Cookie", ck)
	if list := body["tokens"].([]any); code != 200 || len(list) != 1 || list[0].(map[string]any)["hash"] != nil {
		t.Errorf("tokens: %d %v", code, body)
	}
	if code, _ := e.do(t, "DELETE", "/v1/manage/mcp-tokens/"+id, "", "", "Cookie", ck, web.CSRFHeader, csrf); code != http.StatusNoContent {
		t.Errorf("revoke: %d", code)
	}
	if code, _ := e.do(t, "POST", "/mcp", secret, ping); code != http.StatusUnauthorized {
		t.Errorf("revoked token: %d", code)
	}
	// The local bridge goes through the admin listener.
	if code, body := e.do(t, "POST", "/v1/admin/mcp", "", ping, "X-Sunlight-Admin", e.admin); code != 200 || body["result"] == nil {
		t.Errorf("admin mcp: %d %v", code, body)
	}
}

func TestServicesEndpoints(t *testing.T) {
	e, _ := newWebEnv(t)
	store, err := settings.Open(filepath.Join(t.TempDir(), "settings.json"), settings.Values{IGDBClientID: "from-flag"})
	if err != nil {
		t.Fatal(err)
	}
	store.Checks.SteamGridDB = func(_ context.Context, key string) error {
		if key != "good" {
			return errors.New("invalid API key")
		}
		return nil
	}
	e.server.Services = store
	e.rebuild(t)
	cookie, csrf := webLogin(t, e)
	ck := "sunlight_session=" + cookie
	if code, _ := e.do(t, "GET", "/v1/manage/services", e.pair(t), ""); code != http.StatusUnauthorized {
		t.Errorf("device reached the services: %d", code)
	}
	if code, body := e.do(t, "PUT", "/v1/manage/services", "", `{"steamgriddb_api_key":"bad"}`, "Cookie", ck, web.CSRFHeader, csrf); code != http.StatusBadRequest ||
		!strings.Contains(body["error"].(map[string]any)["message"].(string), "invalid API key") {
		t.Errorf("bad key: %d %v", code, body)
	}
	code, body := e.do(t, "PUT", "/v1/manage/services", "", `{"steamgriddb_api_key":"good"}`, "Cookie", ck, web.CSRFHeader, csrf)
	if code != 200 || body["steamgriddb_api_key"].(map[string]any)["set"] != true {
		t.Errorf("save: %d %v", code, body)
	}
	if code, _ := e.do(t, "PUT", "/v1/manage/services", "", `{"igdb_client_id":"x"}`, "Cookie", ck, web.CSRFHeader, csrf); code != http.StatusConflict {
		t.Errorf("fixed value: %d", code)
	}
	code, body = e.do(t, "GET", "/v1/manage/services", "", "", "Cookie", ck)
	if code != 200 || body["steamgriddb_api_key"].(map[string]any)["hint"] != "…good" {
		t.Errorf("status: %d %v", code, body)
	}
}

func TestMCPOverHTTP(t *testing.T) {
	e, _ := newCustomEnv(t)
	cookie, csrf := webLogin(t, e)
	_, body := e.do(t, "POST", "/v1/manage/mcp-tokens", "", `{"name":"Claude"}`, "Cookie", "sunlight_session="+cookie, web.CSRFHeader, csrf)
	secret := body["secret"].(string)
	plain := httptest.NewServer(e.server.MCPHTTPHandler())
	defer plain.Close()
	post := func(token string, hdr ...string) int {
		req, _ := http.NewRequest("POST", plain.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(secret); code != 200 {
		t.Errorf("token: %d", code)
	}
	if code := post(""); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	if code := post("", "Cookie", "sunlight_session="+cookie); code != http.StatusUnauthorized {
		t.Errorf("web session accepted over plain HTTP: %d", code)
	}
	if code := post(e.pair(t)); code != http.StatusUnauthorized {
		t.Errorf("device token accepted: %d", code)
	}
	if code := post(secret, "Origin", "http://evil.example"); code != http.StatusForbidden {
		t.Errorf("cross-origin request: %d", code)
	}
}
