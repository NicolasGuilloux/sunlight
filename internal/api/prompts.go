package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/NicolasGuilloux/sunlight/internal/prompt"
)

// Prompts: questions a provider asks during an operation (which library to
// install a game into...). Any authenticated device or web session can
// answer; the first answer wins.

func (s *Server) promptsAvailable(w http.ResponseWriter) bool {
	if s.Prompts == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "prompts are disabled on this server")
		return false
	}
	return true
}

func (s *Server) handlePrompts(w http.ResponseWriter, r *http.Request) {
	if !s.promptsAvailable(w) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"prompts": prompt.LocalizedList(s.Prompts.List(), s.textLanguage(r))})
}

func (s *Server) handlePrompt(w http.ResponseWriter, r *http.Request) {
	if !s.promptsAvailable(w) {
		return
	}
	p, err := s.Prompts.Get(r.PathValue("id"))
	if err != nil {
		s.promptError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p.Localized(s.textLanguage(r)))
}

func (s *Server) handlePromptAnswer(w http.ResponseWriter, r *http.Request) {
	if !s.promptsAvailable(w) {
		return
	}
	var body struct {
		Option string `json:"option"`
	}
	if err := decodeBody(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	id := r.PathValue("id")
	s.Log.Info("prompt answer", "id", id, "option", body.Option, "client", clientName(r))
	p, err := s.Prompts.Answer(id, body.Option, clientName(r))
	if err != nil {
		s.promptError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p.Localized(s.textLanguage(r)))
}

func (s *Server) handlePromptCancel(w http.ResponseWriter, r *http.Request) {
	if !s.promptsAvailable(w) {
		return
	}
	id := r.PathValue("id")
	s.Log.Info("prompt cancel", "id", id, "client", clientName(r))
	p, err := s.Prompts.Cancel(id, clientName(r))
	if err != nil {
		s.promptError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p.Localized(s.textLanguage(r)))
}

func (s *Server) promptError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, prompt.ErrNotFound):
		writeError(w, http.StatusNotFound, "prompt_not_found", "no such prompt")
	case errors.Is(err, prompt.ErrClosed):
		writeError(w, http.StatusConflict, "prompt_closed", "the prompt is no longer open: answered, cancelled or expired")
	case errors.Is(err, prompt.ErrInvalidOption):
		writeError(w, http.StatusBadRequest, "invalid_option", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}
