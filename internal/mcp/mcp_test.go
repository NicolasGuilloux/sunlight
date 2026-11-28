package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/custom"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func newServer(t *testing.T) (*Server, *provider.Registry) {
	t.Helper()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg, _ := provider.NewRegistry()
	m := &custom.Manager{Dir: filepath.Join(t.TempDir(), "providers"), Registry: reg, Env: custom.Env{Log: quiet}}
	if err := m.Load(); err != nil {
		t.Fatal(err)
	}
	return &Server{Backend: Backend{Registry: reg, Custom: m, SunshineApp: "Sunlight",
		Logs: func() []string { return []string{"a", "b", "c"} }}, Name: "sunlight", Version: "test", Log: quiet}, reg
}

type rpcResp struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func call(t *testing.T, s *Server, method string, params any) rpcResp {
	t.Helper()
	p, _ := json.Marshal(params)
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": json.RawMessage(p)})
	out := s.Handle(context.Background(), msg)
	var r rpcResp
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("%s: %v (%s)", method, err, out)
	}
	if string(r.ID) != "7" {
		t.Fatalf("id %s", r.ID)
	}
	return r
}

type toolResult struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	Structured map[string]any `json:"structuredContent"`
	IsError    bool           `json:"isError"`
}

func callTool(t *testing.T, s *Server, name string, args any) toolResult {
	t.Helper()
	r := call(t, s, "tools/call", map[string]any{"name": name, "arguments": args})
	if r.Error != nil {
		t.Fatalf("%s: %+v", name, r.Error)
	}
	var tr toolResult
	json.Unmarshal(r.Result, &tr)
	return tr
}

func TestProtocol(t *testing.T) {
	s, _ := newServer(t)
	r := call(t, s, "initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}})
	var init struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
		Instructions    string         `json:"instructions"`
	}
	json.Unmarshal(r.Result, &init)
	if init.ProtocolVersion != "2025-03-26" || init.Capabilities["tools"] == nil || init.Instructions == "" {
		t.Errorf("initialize %s", r.Result)
	}
	r = call(t, s, "initialize", map[string]any{"protocolVersion": "1999-01-01"})
	json.Unmarshal(r.Result, &init)
	if init.ProtocolVersion != protocolVersions[0] {
		t.Errorf("fallback version %q", init.ProtocolVersion)
	}
	if out := s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); out != nil {
		t.Errorf("notification answered: %s", out)
	}
	if r := call(t, s, "nope", nil); r.Error == nil || r.Error.Code != codeMethodNotFound {
		t.Errorf("unknown method %+v", r)
	}
	if out := s.Handle(context.Background(), []byte(`{`)); !strings.Contains(string(out), "-32700") {
		t.Errorf("parse error %s", out)
	}
	r = call(t, s, "tools/list", nil)
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	json.Unmarshal(r.Result, &list)
	if len(list.Tools) < 15 {
		t.Errorf("only %d tools", len(list.Tools))
	}
	for _, tl := range list.Tools {
		if tl.InputSchema["type"] != "object" {
			t.Errorf("%s: schema %v", tl.Name, tl.InputSchema)
		}
	}
	if r := call(t, s, "tools/call", map[string]any{"name": "nope"}); r.Error == nil {
		t.Error("unknown tool accepted")
	}
}

func TestTools(t *testing.T) {
	s, reg := newServer(t)
	// A game added by hand.
	tr := callTool(t, s, "save_game", map[string]any{"game": map[string]any{"name": "Celeste", "command": "celeste", "tags": []string{"Indie"}}})
	if tr.IsError || tr.Structured["id"] != "celeste" {
		t.Fatalf("save_game %+v", tr)
	}
	// Strict arguments: a typo is an error the model can read.
	tr = callTool(t, s, "save_game", map[string]any{"game": map[string]any{"name": "X", "comand": "x"}})
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "comand") {
		t.Errorf("typo accepted: %+v", tr)
	}

	// A provider written by the assistant: preview, then save.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Shadow of the Colossus (USA).iso"), []byte("x"), 0o644)
	def := map[string]any{"id": "pcsx2", "name": "PlayStation 2", "executable": "/opt/pcsx2", "command": "{exe} -fullscreen {path}",
		"scan": []map[string]any{{"path": dir, "extensions": []string{".iso"}, "label": "PS2", "clean_names": true}}}
	tr = callTool(t, s, "preview_provider", map[string]any{"definition": def})
	if tr.IsError || tr.Structured["total"] != float64(1) {
		t.Fatalf("preview %+v", tr)
	}
	if !strings.Contains(tr.Content[0].Text, "/opt/pcsx2") || !strings.Contains(tr.Content[0].Text, "executable /opt/pcsx2 not found") {
		t.Errorf("preview should show the command and warn about the executable: %s", tr.Content[0].Text)
	}
	if _, ok := reg.Get("pcsx2"); ok {
		t.Fatal("preview registered the provider")
	}
	if tr = callTool(t, s, "save_provider", map[string]any{"definition": def}); tr.IsError {
		t.Fatalf("save %+v", tr)
	}
	tr = callTool(t, s, "list_games", map[string]any{"provider": "pcsx2"})
	if tr.Structured["total"] != float64(1) || !strings.Contains(tr.Content[0].Text, "Shadow of the Colossus") {
		t.Errorf("list %s", tr.Content[0].Text)
	}
	bad := map[string]any{"id": "bad", "name": "Bad", "scan": []map[string]any{{"path": "relative"}}}
	if tr = callTool(t, s, "save_provider", map[string]any{"definition": bad}); !tr.IsError {
		t.Error("invalid definition saved")
	}
	if tr = callTool(t, s, "get_provider", map[string]any{"id": "pcsx2"}); tr.IsError || tr.Structured["game_count"] != float64(1) {
		t.Errorf("get_provider %+v", tr)
	}
	if tr = callTool(t, s, "delete_game", map[string]any{"provider": "custom", "id": "celeste"}); tr.IsError {
		t.Errorf("delete_game %+v", tr)
	}
	if tr = callTool(t, s, "delete_provider", map[string]any{"id": "pcsx2"}); tr.IsError {
		t.Errorf("delete_provider %+v", tr)
	}

	tr = callTool(t, s, "list_files", map[string]any{"path": dir, "pattern": "*.ISO"})
	if tr.Structured["total"] != float64(1) {
		t.Errorf("list_files %s", tr.Content[0].Text)
	}
	if tr = callTool(t, s, "list_files", map[string]any{"path": "relative"}); !tr.IsError {
		t.Error("relative path accepted")
	}
	if tr = callTool(t, s, "read_logs", map[string]any{"lines": 2}); !strings.Contains(tr.Content[0].Text, `"c"`) || strings.Contains(tr.Content[0].Text, `"a"`) {
		t.Errorf("logs %s", tr.Content[0].Text)
	}
	if tr = callTool(t, s, "launch_game", map[string]any{"provider": "custom", "id": "x"}); !tr.IsError {
		t.Error("launch without sessions")
	}
	if tr = callTool(t, s, "provider_format", nil); !strings.Contains(tr.Content[0].Text, "{path}") {
		t.Error("format doc")
	}
}

func TestHTTP(t *testing.T) {
	s, _ := newServer(t)
	srv := httptest.NewServer(s)
	defer srv.Close()
	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"result":{}`) {
		t.Errorf("ping %d %s", resp.StatusCode, b)
	}
	resp, _ = http.Post(srv.URL, "application/json", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("notification %d", resp.StatusCode)
	}
	resp, _ = http.Get(srv.URL)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET %d", resp.StatusCode)
	}
}

func TestCancelInstallTool(t *testing.T) {
	s, _ := newServer(t)
	tr := callTool(t, s, "cancel_install", map[string]any{"provider": "custom", "id": "x"})
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "cannot cancel") {
		t.Errorf("cancel on a provider without installs: %+v", tr)
	}
}
