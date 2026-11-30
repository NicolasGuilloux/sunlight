package api

import (
	"errors"
	"net/http"

	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
)

// FeatureSunshineRestart is listed in /v1/info features when Sunlight
// watches Sunshine: GET /v1/sunshine, POST /v1/sunshine/restart, events
// sunshine.status and sunshine.restarted.
const FeatureSunshineRestart = "sunshine_restart"

func (s *Server) sunshineAvailable(w http.ResponseWriter) bool {
	if s.SunshineHealth == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "Sunshine was not found on this server")
		return false
	}
	return true
}

// handleSunshine reports whether Sunshine works and can be restarted now.
func (s *Server) handleSunshine(w http.ResponseWriter, r *http.Request) {
	if !s.sunshineAvailable(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.SunshineHealth.Refresh(r.Context()).Localized(s.textLanguage(r)))
}

// handleSunshineRestart restarts Sunshine, never while it streams or runs
// an app.
func (s *Server) handleSunshineRestart(w http.ResponseWriter, r *http.Request) {
	if !s.sunshineAvailable(w) {
		return
	}
	lang := s.textLanguage(r)
	err := s.SunshineHealth.Restart(r.Context())
	var busy *sunshine.BusyError
	switch {
	case err == nil:
		s.Log.Info("sunshine restart requested", "client", clientName(r))
		writeJSON(w, http.StatusAccepted, map[string]any{"state": sunshine.StateRestarting})
	case errors.As(err, &busy):
		s.Log.Info("sunshine restart refused: busy", "client", clientName(r), "reason", busy.Code)
		writeErrorDetail(w, http.StatusConflict, "sunshine_busy", busy.Text.String(lang), map[string]any{"busy_code": busy.Code})
	case errors.Is(err, sunshine.ErrRestarting):
		writeError(w, http.StatusConflict, "sunshine_restarting", "Sunshine is already restarting")
	case errors.Is(err, sunshine.ErrNotSupported):
		writeError(w, http.StatusNotImplemented, "not_supported", "no way to restart Sunshine is configured (--sunshine-restart-cmd)")
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}

// writeErrorDetail writes an error with extra fields next to code and
// message.
func writeErrorDetail(w http.ResponseWriter, status int, code, msg string, extra map[string]any) {
	e := map[string]any{"code": code, "message": msg}
	for k, v := range extra {
		e[k] = v
	}
	writeJSON(w, status, map[string]any{"error": e})
}
