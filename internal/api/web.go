package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/settings"
	"github.com/NicolasGuilloux/sunlight/internal/web"
)

func (s *Server) handleWebLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	addr := remoteIP(r).String()
	sess, err := s.Web.Login(body.Password, addr)
	switch {
	case errors.Is(err, web.ErrLocked):
		s.Log.Warn("web login locked", "addr", addr)
		writeError(w, http.StatusTooManyRequests, "too_many_requests", err.Error())
		return
	case errors.Is(err, web.ErrNoPassword):
		writeError(w, http.StatusServiceUnavailable, "no_password", "no web password: run `sunlight web reset-password` on the PC")
		return
	case err != nil:
		s.Log.Warn("web login failed", "addr", addr)
		writeError(w, http.StatusUnauthorized, "bad_password", err.Error())
		return
	}
	s.Log.Info("web login", "addr", addr)
	http.SetCookie(w, &http.Cookie{
		Name: web.CookieName, Value: sess.Token, Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
		MaxAge: int((7 * 24 * time.Hour).Seconds()),
	})
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleWebLogout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := s.webSession(r); ok {
		s.Web.Logout(sess.Token)
	}
	http.SetCookie(w, &http.Cookie{Name: web.CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWebSession(w http.ResponseWriter, r *http.Request) {
	p, _ := r.Context().Value(ctxKey{}).(principal)
	writeJSON(w, http.StatusOK, p.web)
}

// handleWebPassword changes the web password from the UI (current one
// required). Every session ends, including this one.
func (s *Server) handleWebPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if !s.Web.Matches(body.Current) {
		writeError(w, http.StatusForbidden, "bad_password", "the current password is wrong")
		return
	}
	if err := s.Web.SetPassword(body.New); err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	s.Log.Info("web password changed", "by", clientName(r))
	w.WriteHeader(http.StatusNoContent)
}

// handleAdminWebPassword sets the web password from the local CLI; without a
// password in the body it generates one and returns it.
func (s *Server) handleAdminWebPassword(w http.ResponseWriter, r *http.Request) {
	if s.Web == nil {
		writeError(w, http.StatusNotFound, "not_found", "the web UI is disabled (--web=false)")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if r.ContentLength != 0 {
		if err := decodeBody(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
			return
		}
	}
	generated := body.Password == ""
	if generated {
		body.Password = web.GeneratePassword()
	}
	if err := s.Web.SetPassword(body.Password); err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	s.Log.Info("web password set from the local CLI")
	out := map[string]any{"ok": true}
	if generated {
		out["password"] = body.Password
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	lines := []string{}
	if s.Logs != nil {
		lines = s.Logs()
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var v any = map[string]any{}
	if s.Settings != nil {
		v = s.Settings()
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": v})
}

func (s *Server) handleServices(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Services.Status())
}

// handleServicesPut changes API keys; new keys are checked against the
// service first (400 with the reason when rejected).
func (s *Server) handleServicesPut(w http.ResponseWriter, r *http.Request) {
	var p settings.Patch
	if err := decodeStrict(r, &p, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return
	}
	if err := s.Services.Apply(r.Context(), p); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, settings.ErrFixed) {
			code = http.StatusConflict
		}
		writeError(w, code, "invalid_settings", err.Error())
		return
	}
	s.Log.Info("service keys changed", "by", clientName(r))
	writeJSON(w, http.StatusOK, s.Services.Status())
}
