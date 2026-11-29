package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/prompt"
)

func TestPromptTools(t *testing.T) {
	s, _ := newServer(t)
	if tr := callTool(t, s, "list_prompts", map[string]any{}); !tr.IsError {
		t.Errorf("list without prompts: %+v", tr)
	}
	s.Prompts = prompt.NewManager(nil, "en", nil)
	tk, err := s.Prompts.Open(prompt.Prompt{Provider: "steam", GameID: "620", Title: "Where to install Portal 2?", Options: []prompt.Option{
		{ID: "/a", Label: "/a"}, {ID: "/b", Label: "/b", Disabled: true, DisabledReason: "full"}}})
	if err != nil {
		t.Fatal(err)
	}
	tr := callTool(t, s, "list_prompts", map[string]any{})
	ps, _ := tr.Structured["prompts"].([]any)
	if tr.IsError || len(ps) != 1 || ps[0].(map[string]any)["id"] != tk.ID() {
		t.Fatalf("list: %+v", tr)
	}
	if tr := callTool(t, s, "answer_prompt", map[string]any{"id": tk.ID(), "option": "/b"}); !tr.IsError || !strings.Contains(tr.Content[0].Text, "disabled") {
		t.Errorf("disabled option: %+v", tr)
	}
	if tr := callTool(t, s, "answer_prompt", map[string]any{"id": tk.ID()}); !tr.IsError {
		t.Errorf("no option: %+v", tr)
	}
	tr = callTool(t, s, "answer_prompt", map[string]any{"id": tk.ID(), "option": "/a"})
	if p, _ := tr.Structured["prompt"].(map[string]any); tr.IsError || p["state"] != "answered" || p["answer"] != "/a" {
		t.Fatalf("answer: %+v", tr)
	}
	if ans, err := tk.Wait(context.Background()); ans != "/a" || err != nil {
		t.Errorf("provider got %q %v", ans, err)
	}
	if tr := callTool(t, s, "answer_prompt", map[string]any{"id": tk.ID(), "option": "/a"}); !tr.IsError {
		t.Errorf("second answer: %+v", tr)
	}

	tk, _ = s.Prompts.Open(prompt.Prompt{Provider: "steam", Title: "t", Options: []prompt.Option{{ID: "x", Label: "X"}}})
	tr = callTool(t, s, "answer_prompt", map[string]any{"id": tk.ID(), "cancel": true})
	if p, _ := tr.Structured["prompt"].(map[string]any); tr.IsError || p["state"] != "cancelled" {
		t.Errorf("cancel: %+v", tr)
	}
	if _, err := tk.Wait(context.Background()); err != prompt.ErrCancelled {
		t.Errorf("provider got %v", err)
	}
}
