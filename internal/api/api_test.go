package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/auth"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/session"
)

type fakeStore struct {
	mu        sync.Mutex
	games     map[string]provider.Game
	installed []string
	broker    *events.Broker
	downloads []provider.Download // Downloads, when set
}

func (f *fakeStore) ID() string   { return "steam" }
func (f *fakeStore) Name() string { return "Steam" }
func (f *fakeStore) LaunchPlan(_ context.Context, id string, _ provider.SunshineEnv) (provider.LaunchPlan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.games[id]
	switch {
	case !ok:
		return provider.LaunchPlan{}, provider.ErrNotFound
	case !g.Installed:
		return provider.LaunchPlan{}, provider.ErrNotInstalled
	}
	return provider.LaunchPlan{Name: g.Name, Command: []string{"true"}}, nil
}

// emuProvider lists games but cannot install nor launch them.
type emuProvider struct{}

func (emuProvider) ID() string   { return "emu" }
func (emuProvider) Name() string { return "Emulator" }
func (emuProvider) Games(context.Context, provider.ListOptions) ([]provider.Game, error) {
	return []provider.Game{{Provider: "emu", ID: "zelda", Name: "Zelda", Installed: true, State: provider.StateInstalled,
		Categories: []string{"Adventure"}, Tags: []string{"favorites"}}}, nil
}
func (emuProvider) Game(_ context.Context, id string) (provider.Game, error) {
	if id != "zelda" {
		return provider.Game{}, provider.ErrNotFound
	}
	return provider.Game{Provider: "emu", ID: "zelda", Name: "Zelda", Installed: true}, nil
}
func (emuProvider) Status(context.Context) any { return nil }
func (f *fakeStore) Games(context.Context, provider.ListOptions) ([]provider.Game, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []provider.Game
	for _, id := range []string{"570", "620"} {
		out = append(out, f.games[id])
	}
	return out, nil
}
func (f *fakeStore) Game(_ context.Context, id string) (provider.Game, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id == "x" {
		return provider.Game{}, provider.ErrInvalidID
	}
	g, ok := f.games[id]
	if !ok {
		return provider.Game{}, provider.ErrNotFound
	}
	return g, nil
}
func (f *fakeStore) Install(_ context.Context, id string) (provider.Download, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.games[id]
	if !ok {
		return provider.Download{}, provider.ErrNotFound
	}
	if g.Installed {
		return provider.Download{}, provider.ErrAlreadyInstalled
	}
	f.installed = append(f.installed, id)
	d := provider.Download{Provider: "steam", ID: id, Name: g.Name, State: provider.StateRequested}
	f.broker.Publish(events.InstallRequested, d)
	return d, nil
}
func (f *fakeStore) Uninstall(_ context.Context, id string) error {
	if g := f.games[id]; !g.Installed {
		return provider.ErrNotInstalled
	}
	return nil
}
func (f *fakeStore) Downloads() []provider.Download {
	if f.downloads != nil {
		return f.downloads
	}
	return []provider.Download{{Provider: "steam", ID: "1145360", Name: "Hades", State: provider.StateDownloading}}
}
func (f *fakeStore) Libraries(context.Context) ([]provider.Library, error) {
	return []provider.Library{{Provider: "steam", Path: "/games", FreeBytes: 10, TotalBytes: 20, Games: 1}}, nil
}
func (f *fakeStore) Status(context.Context) any { return map[string]string{"owned_source": "local"} }

type testEnv struct {
	server *Server
	srv    *httptest.Server
	adm    *httptest.Server
	auth   *auth.Manager
	broker *events.Broker
	store  *fakeStore
	admin  string
}

func newEnv(t *testing.T) *testEnv { return newEnvWith(t, nil) }

// newEnvWith lets a test set more Server fields before Handler() runs.
func newEnvWith(t *testing.T, setup func(*Server)) *testEnv {
	m, err := auth.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := events.NewBroker()
	st := &fakeStore{broker: b, games: map[string]provider.Game{
		"570": {Provider: "steam", ID: "570", Name: "Dota 2", Installed: true, State: provider.StateInstalled,
			Categories: []string{"Action", "Strategy"}, Tags: []string{"Multi-player", "Favorites"}},
		"620": {Provider: "steam", ID: "620", Name: "Portal 2", State: provider.StateNotInstalled,
			Categories: []string{"Action", "Adventure"}, Tags: []string{"Single-player"}},
	}}
	reg, err := provider.NewRegistry(st, emuProvider{})
	if err != nil {
		t.Fatal(err)
	}
	reg.Log = discardLogger()
	sessions := &session.Manager{Planner: reg, Events: b, Log: discardLogger()}
	reg.Sessions = sessions
	s := &Server{Providers: reg, Sessions: sessions, SunshineApp: "Sunlight", Auth: m, Events: b, AdminToken: "admin-secret",
		Info: Info{Name: "pc", ID: m.ServerID(), Fingerprint: "ab"}, Heartbeat: 50 * time.Millisecond, Log: discardLogger()}
	if setup != nil {
		setup(s)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	adm := httptest.NewServer(s.AdminHandler())
	t.Cleanup(adm.Close)
	return &testEnv{server: s, srv: srv, adm: adm, auth: m, broker: b, store: st, admin: "admin-secret"}
}

// rebuild restarts the test servers after changing e.server.
func (e *testEnv) rebuild(t *testing.T) {
	e.srv.Close()
	e.adm.Close()
	e.srv = httptest.NewServer(e.server.Handler())
	t.Cleanup(e.srv.Close)
	e.adm = httptest.NewServer(e.server.AdminHandler())
	t.Cleanup(e.adm.Close)
}

func decodeResp(t *testing.T, resp *http.Response, v any) {
	t.Helper()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func (e *testEnv) do(t *testing.T, method, path, token, body string, hdr ...string) (int, map[string]any) {
	t.Helper()
	base := e.srv.URL
	if strings.HasPrefix(path, "/v1/admin/") {
		base = e.adm.URL
	}
	req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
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
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: bad JSON %q", method, path, raw)
		}
	}
	return resp.StatusCode, out
}

// pair runs the whole pairing flow over HTTP and returns the token.
func (e *testEnv) pair(t *testing.T) string {
	t.Helper()
	code, body := e.do(t, "POST", "/v1/pair", "", `{"name":"iPhone","pin":"4321"}`)
	if code != http.StatusAccepted {
		t.Fatalf("pair: %d %v", code, body)
	}
	id := body["pair_id"].(string)
	if code, body := e.do(t, "GET", "/v1/pair/"+id, "", ""); code != 200 || body["status"] != "pending" {
		t.Fatalf("status: %d %v", code, body)
	}
	if code, _ := e.do(t, "POST", "/v1/admin/pairings/approve", "", `{"pin":"4321"}`); code != http.StatusForbidden {
		t.Fatalf("approve without admin token: %d", code)
	}
	code, body = e.do(t, "GET", "/v1/admin/pairings", "", "", "X-Sunlight-Admin", e.admin)
	if code != 200 || len(body["pairings"].([]any)) != 1 {
		t.Fatalf("pairings: %d %v", code, body)
	}
	if code, body := e.do(t, "POST", "/v1/admin/pairings/approve", "", `{"pin":"4321"}`, "X-Sunlight-Admin", e.admin); code != 200 || body["token_sha256"] != nil {
		t.Fatalf("approve: %d %v", code, body)
	}
	code, body = e.do(t, "GET", "/v1/pair/"+id, "", "")
	if code != 200 || body["status"] != "approved" {
		t.Fatalf("status: %d %v", code, body)
	}
	return body["token"].(string)
}

func TestPairingAndAuth(t *testing.T) {
	e := newEnv(t)
	if code, _ := e.do(t, "GET", "/v1/games", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated games: %d", code)
	}
	if code, body := e.do(t, "GET", "/v1/info", "", ""); code != 200 || body["paired"] != false || body["fingerprint"] != "ab" {
		t.Fatalf("info: %d %v", code, body)
	}
	token := e.pair(t)
	if code, body := e.do(t, "GET", "/v1/info", token, ""); body["paired"] != true {
		t.Fatalf("info paired: %d %v", code, body)
	}
	if code, _ := e.do(t, "GET", "/v1/games", "wrong", ""); code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", code)
	}
	code, body := e.do(t, "GET", "/v1/admin/clients", "", "", "X-Sunlight-Admin", e.admin)
	clients := body["clients"].([]any)
	if code != 200 || len(clients) != 1 {
		t.Fatalf("clients: %d %v", code, body)
	}
	c := clients[0].(map[string]any)
	if c["token_sha256"] != nil {
		t.Error("token hash exposed")
	}
	if code, _ := e.do(t, "DELETE", "/v1/admin/clients/"+c["id"].(string), "", "", "X-Sunlight-Admin", e.admin); code != http.StatusNoContent {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := e.do(t, "GET", "/v1/games", token, ""); code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d", code)
	}
	if code, _ := e.do(t, "POST", "/v1/pair", "", `{"name":"x","pin":"12"}`); code != http.StatusBadRequest {
		t.Fatalf("bad pin: %d", code)
	}
	if code, _ := e.do(t, "GET", "/v1/pair/nope", "", ""); code != http.StatusNotFound {
		t.Fatalf("unknown pair id: %d", code)
	}
}

func TestGameEndpoints(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)

	code, body := e.do(t, "GET", "/v1/games", tok, "")
	if code != 200 || len(body["games"].([]any)) != 3 {
		t.Fatalf("games: %d %v", code, body)
	}
	if first := body["games"].([]any)[0].(map[string]any); first["name"] != "Dota 2" || first["provider"] != "steam" {
		t.Errorf("games not sorted by name: %v", first)
	}
	if _, body := e.do(t, "GET", "/v1/games?installed=true", tok, ""); len(body["games"].([]any)) != 2 {
		t.Errorf("installed filter: %v", body)
	}
	if _, body := e.do(t, "GET", "/v1/games?provider=emu", tok, ""); len(body["games"].([]any)) != 1 {
		t.Errorf("provider filter: %v", body)
	}
	if code, body := e.do(t, "GET", "/v1/games?provider=gog", tok, ""); code != 404 || body["error"].(map[string]any)["code"] != "unknown_provider" {
		t.Errorf("unknown provider filter: %d %v", code, body)
	}
	for query, want := range map[string]int{
		"category=action":                   2,
		"category=Action&category=Strategy": 1,
		"tag=Favorites":                     2, // case-insensitive, across providers
		"tag=favorites&provider=emu":        1,
		"category=Action&installed=false":   1,
		"q=port":                            1,
		"category=Racing":                   0,
	} {
		if _, body := e.do(t, "GET", "/v1/games?"+query, tok, ""); len(body["games"].([]any)) != want {
			t.Errorf("games?%s: %d games, want %d", query, len(body["games"].([]any)), want)
		}
	}
	code, body = e.do(t, "GET", "/v1/categories", tok, "")
	if code != 200 {
		t.Fatalf("categories: %d %v", code, body)
	}
	cats := body["categories"].([]any)
	if first := cats[0].(map[string]any); first["name"] != "Action" || first["count"] != 2.0 || len(cats) != 3 {
		t.Errorf("categories %v", cats)
	}
	if tags := body["tags"].([]any); tags[0].(map[string]any)["name"] != "Favorites" || tags[0].(map[string]any)["count"] != 2.0 {
		t.Errorf("tags %v", tags)
	}
	if _, body := e.do(t, "GET", "/v1/categories?provider=emu", tok, ""); len(body["categories"].([]any)) != 1 {
		t.Errorf("filtered categories %v", body)
	}
	code, body = e.do(t, "GET", "/v1/providers", tok, "")
	if code != 200 || len(body["providers"].([]any)) != 2 {
		t.Fatalf("providers: %d %v", code, body)
	}
	steamCaps := body["providers"].([]any)[0].(map[string]any)["capabilities"].(map[string]any)
	emuCaps := body["providers"].([]any)[1].(map[string]any)["capabilities"].(map[string]any)
	if steamCaps["launch"] != true || steamCaps["install"] != true || emuCaps["launch"] != false || emuCaps["install"] != false {
		t.Errorf("capabilities: steam %v, emu %v", steamCaps, emuCaps)
	}
	if code, body := e.do(t, "GET", "/v1/games/steam/570", tok, ""); code != 200 || body["name"] != "Dota 2" {
		t.Errorf("game: %d %v", code, body)
	}
	for path, want := range map[string]int{
		"/v1/games/steam/999": 404,
		"/v1/games/steam/x":   400,
		"/v1/games/gog/1":     404,
	} {
		if code, _ := e.do(t, "GET", path, tok, ""); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
	if code, body := e.do(t, "POST", "/v1/games/steam/620/install", tok, ""); code != http.StatusAccepted || body["state"] != "install_requested" {
		t.Errorf("install: %d %v", code, body)
	}
	if code, body := e.do(t, "POST", "/v1/games/steam/570/install", tok, ""); code != http.StatusConflict || body["error"].(map[string]any)["code"] != "already_installed" {
		t.Errorf("install installed: %d %v", code, body)
	}
	if code, _ := e.do(t, "POST", "/v1/games/steam/620/uninstall", tok, ""); code != http.StatusConflict {
		t.Errorf("uninstall not installed: %d", code)
	}
	if code, _ := e.do(t, "POST", "/v1/games/steam/570/uninstall", tok, ""); code != http.StatusAccepted {
		t.Errorf("uninstall: %d", code)
	}
	if code, body := e.do(t, "POST", "/v1/games/emu/zelda/install", tok, ""); code != http.StatusNotImplemented || body["error"].(map[string]any)["code"] != "not_supported" {
		t.Errorf("install without capability: %d %v", code, body)
	}
	if code, body := e.do(t, "GET", "/v1/downloads", tok, ""); code != 200 || len(body["downloads"].([]any)) != 1 {
		t.Errorf("downloads: %d %v", code, body)
	}
	code, body = e.do(t, "GET", "/v1/system", tok, "")
	if code != 200 || len(body["libraries"].([]any)) != 1 || body["providers"].(map[string]any)["steam"] == nil {
		t.Errorf("system: %d %v", code, body)
	}
	if code, _ := e.do(t, "GET", "/v1/nope", tok, ""); code != 404 {
		t.Errorf("unknown route: %d", code)
	}
	// The admin API is not served on the LAN port.
	resp, err := http.Get(e.srv.URL + "/v1/admin/clients")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("admin on LAN port: %d", resp.StatusCode)
	}
}

func TestLaunchAndStopEndpoints(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)
	code, body := e.do(t, "POST", "/v1/games/steam/570/launch", tok, "")
	if code != http.StatusAccepted || body["sunshine_app"] != "Sunlight" {
		t.Fatalf("launch: %d %v", code, body)
	}
	if p := body["pending"].(map[string]any); p["game_id"] != "570" || p["name"] != "Dota 2" || p["client"] != "iPhone" {
		t.Errorf("pending: %v", p)
	}
	code, body = e.do(t, "GET", "/v1/sessions", tok, "")
	if code != 200 || body["pending"] == nil || len(body["sessions"].([]any)) != 0 {
		t.Errorf("sessions: %d %v", code, body)
	}
	for path, want := range map[string]struct {
		code int
		err  string
	}{
		"/v1/games/steam/620/launch": {409, "not_installed"},
		"/v1/games/steam/999/launch": {404, "not_found"},
		"/v1/games/emu/zelda/launch": {501, "not_supported"},
		"/v1/games/gog/1/launch":     {404, "unknown_provider"},
		"/v1/games/steam/570/stop":   {409, "not_running"},
		"/v1/games/gog/1/stop":       {404, "unknown_provider"},
	} {
		code, body := e.do(t, "POST", path, tok, "")
		if code != want.code || body["error"].(map[string]any)["code"] != want.err {
			t.Errorf("%s: %d %v, want %d %s", path, code, body, want.code, want.err)
		}
	}
}

func TestEventsStream(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	r := bufio.NewReader(resp.Body)
	next := func() (string, string) {
		var typ, data string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				typ = line[7:]
			case strings.HasPrefix(line, "data: "):
				data = line[6:]
			case line == "" && typ != "":
				return typ, data
			}
		}
	}
	if typ, data := next(); typ != "snapshot" || !strings.Contains(data, "Hades") {
		t.Fatalf("first event %s %s", typ, data)
	}
	for e.broker.Subscribers() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	go func() {
		req, _ := http.NewRequest("POST", e.srv.URL+"/v1/games/steam/620/install", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	if typ, data := next(); typ != events.InstallRequested || !strings.Contains(data, `"id":"620"`) {
		t.Fatalf("event %s %s", typ, data)
	}
	// Heartbeats keep the stream alive.
	line := ""
	for !strings.HasPrefix(line, ": ping") {
		line, err = r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestLANFilter(t *testing.T) {
	for ip, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "192.168.1.10": true, "10.0.0.2": true, "172.16.5.4": true,
		"fe80::1": true, "fd00::1": true, "169.254.1.1": true,
		"8.8.8.8": false, "2001:4860::8888": false, "100.64.0.1": false,
	} {
		if got := IsLAN(net.ParseIP(ip)); got != want {
			t.Errorf("IsLAN(%s) = %v", ip, got)
		}
	}
	s := &Server{Log: discardLogger()}
	h := s.lanOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for addr, want := range map[string]int{"8.8.8.8:1234": 403, "192.168.1.2:1234": 204, "100.100.1.1:5": 403} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/v1/info", nil)
		req.RemoteAddr = addr
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", addr, rec.Code, want)
		}
	}
	_, tailnet, _ := net.ParseCIDR("100.64.0.0/10")
	s.Allowed = []*net.IPNet{tailnet}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/v1/info", nil)
	req.RemoteAddr = "100.100.1.1:5"
	h.ServeHTTP(rec, req)
	if rec.Code != 204 {
		t.Errorf("allowed CIDR: %d", rec.Code)
	}
}

func TestAdminRejectsNonLoopback(t *testing.T) {
	s := &Server{AdminToken: "t", Log: discardLogger()}
	h := s.admin(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	req := httptest.NewRequest("GET", "/v1/admin/clients", nil)
	req.RemoteAddr = "192.168.1.2:1"
	req.Header.Set("X-Sunlight-Admin", "t")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("LAN admin: %d", rec.Code)
	}
}
