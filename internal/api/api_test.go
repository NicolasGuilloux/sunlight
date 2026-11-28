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
	"github.com/NicolasGuilloux/sunlight/internal/catalog"
	"github.com/NicolasGuilloux/sunlight/internal/events"
)

type fakeStore struct {
	mu        sync.Mutex
	games     map[string]catalog.Game
	installed []string
	broker    *events.Broker
}

func (f *fakeStore) Name() string { return "steam" }
func (f *fakeStore) Games(context.Context, catalog.ListOptions) ([]catalog.Game, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []catalog.Game
	for _, id := range []string{"570", "620"} {
		out = append(out, f.games[id])
	}
	return out, nil
}
func (f *fakeStore) Game(_ context.Context, id string) (catalog.Game, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id == "x" {
		return catalog.Game{}, catalog.ErrInvalidID
	}
	g, ok := f.games[id]
	if !ok {
		return catalog.Game{}, catalog.ErrNotFound
	}
	return g, nil
}
func (f *fakeStore) Install(_ context.Context, id string) (catalog.Download, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.games[id]
	if !ok {
		return catalog.Download{}, catalog.ErrNotFound
	}
	if g.Installed {
		return catalog.Download{}, catalog.ErrAlreadyInstalled
	}
	f.installed = append(f.installed, id)
	d := catalog.Download{Store: "steam", ID: id, Name: g.Name, State: catalog.StateRequested}
	f.broker.Publish(events.InstallRequested, d)
	return d, nil
}
func (f *fakeStore) Uninstall(_ context.Context, id string) error {
	if g := f.games[id]; !g.Installed {
		return catalog.ErrNotInstalled
	}
	return nil
}
func (f *fakeStore) Downloads() []catalog.Download {
	return []catalog.Download{{Store: "steam", ID: "1145360", Name: "Hades", State: catalog.StateDownloading}}
}
func (f *fakeStore) Libraries(context.Context) ([]catalog.Library, error) {
	return []catalog.Library{{Store: "steam", Path: "/games", FreeBytes: 10, TotalBytes: 20, Games: 1}}, nil
}
func (f *fakeStore) Status(context.Context) any { return map[string]string{"owned_source": "local"} }

type testEnv struct {
	srv    *httptest.Server
	adm    *httptest.Server
	auth   *auth.Manager
	broker *events.Broker
	store  *fakeStore
	admin  string
}

func newEnv(t *testing.T) *testEnv {
	m, err := auth.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := events.NewBroker()
	st := &fakeStore{broker: b, games: map[string]catalog.Game{
		"570": {Store: "steam", ID: "570", Name: "Dota 2", Installed: true, State: catalog.StateInstalled},
		"620": {Store: "steam", ID: "620", Name: "Portal 2", State: catalog.StateNotInstalled},
	}}
	s := &Server{Stores: []catalog.Store{st}, Auth: m, Events: b, AdminToken: "admin-secret",
		Info: Info{Name: "pc", ID: m.ServerID(), Fingerprint: "ab"}, Heartbeat: 50 * time.Millisecond}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	adm := httptest.NewServer(s.AdminHandler())
	t.Cleanup(adm.Close)
	return &testEnv{srv: srv, adm: adm, auth: m, broker: b, store: st, admin: "admin-secret"}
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
	if code != 200 || len(body["games"].([]any)) != 2 {
		t.Fatalf("games: %d %v", code, body)
	}
	if _, body := e.do(t, "GET", "/v1/games?installed=true", tok, ""); len(body["games"].([]any)) != 1 {
		t.Errorf("installed filter: %v", body)
	}
	if _, body := e.do(t, "GET", "/v1/games?store=gog", tok, ""); len(body["games"].([]any)) != 0 {
		t.Errorf("store filter: %v", body)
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
	if code, body := e.do(t, "GET", "/v1/downloads", tok, ""); code != 200 || len(body["downloads"].([]any)) != 1 {
		t.Errorf("downloads: %d %v", code, body)
	}
	code, body = e.do(t, "GET", "/v1/system", tok, "")
	if code != 200 || len(body["libraries"].([]any)) != 1 || body["stores"].(map[string]any)["steam"] == nil {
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
