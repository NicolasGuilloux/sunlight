package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func TestReadyTools(t *testing.T) {
	s, _ := newServer(t)
	if tr := callTool(t, s, "get_ready", map[string]any{"provider": "steam", "id": "570"}); !tr.IsError {
		t.Error("get_ready without a backend")
	}
	saved := map[string]*provider.ReadyConfig{}
	s.GetReady = func(_ context.Context, p, id string) (any, error) {
		return map[string]any{"override": saved[p+"/"+id]}, nil
	}
	s.SetReady = func(_ context.Context, p, id string, c *provider.ReadyConfig) (any, error) {
		if c != nil {
			if err := c.Validate(); err != nil {
				return nil, err
			}
		}
		saved[p+"/"+id] = c
		return map[string]any{"override": c}, nil
	}
	tr := callTool(t, s, "set_ready", map[string]any{"provider": "emu", "id": "oot", "ready": map[string]any{
		"timeout_seconds": 60, "probes": []map[string]any{{"type": "log", "path": "/tmp/emu.log", "pattern": "^Boot done"}}}})
	if tr.IsError || saved["emu/oot"] == nil || saved["emu/oot"].Probes[0].Pattern != "^Boot done" {
		t.Fatalf("set_ready %+v %+v", tr, saved)
	}
	// A typo in a probe is an error the model can read.
	tr = callTool(t, s, "set_ready", map[string]any{"provider": "emu", "id": "oot", "ready": map[string]any{
		"probes": []map[string]any{{"type": "log", "path": "/x", "patern": "y"}}}})
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "patern") {
		t.Errorf("typo accepted: %+v", tr)
	}
	tr = callTool(t, s, "set_ready", map[string]any{"provider": "emu", "id": "oot", "ready": map[string]any{"match": "most"}})
	if !tr.IsError {
		t.Error("invalid match accepted")
	}
	if tr = callTool(t, s, "set_ready", map[string]any{"provider": "emu", "id": "oot", "ready": nil}); tr.IsError || saved["emu/oot"] != nil {
		t.Errorf("reset %+v", tr)
	}
	if tr = callTool(t, s, "provider_format", nil); !strings.Contains(tr.Content[0].Text, "timeout_seconds") {
		t.Error("format doc lacks ready")
	}
}
