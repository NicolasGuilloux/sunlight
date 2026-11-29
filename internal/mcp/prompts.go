package mcp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/NicolasGuilloux/sunlight/internal/prompt"
)

func (s *Server) listPrompts(context.Context, json.RawMessage) (any, error) {
	if s.Prompts == nil {
		return nil, errNotAvailable
	}
	return map[string]any{"prompts": s.Prompts.List()}, nil
}

func (s *Server) answerPrompt(_ context.Context, args json.RawMessage) (any, error) {
	if s.Prompts == nil {
		return nil, errNotAvailable
	}
	var a struct {
		ID     string `json:"id"`
		Option string `json:"option"`
		Cancel bool   `json:"cancel"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	var p prompt.Prompt
	var err error
	switch {
	case a.Cancel:
		p, err = s.Prompts.Cancel(a.ID, "mcp")
	case a.Option == "":
		return nil, errors.New("option is required (or cancel: true)")
	default:
		p, err = s.Prompts.Answer(a.ID, a.Option, "mcp")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"prompt": p}, nil
}
