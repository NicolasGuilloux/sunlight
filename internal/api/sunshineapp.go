package api

import (
	"net/http"

	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
)

// handleSunshineApp reports whether Sunshine has the generic app whose
// command is `sunlight launch`: without it, no game can start.
func (s *Server) handleSunshineApp(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.sunshineAppCheck())
}

// handleSunshineAppAdd writes the app to Sunshine's apps.json (keeping a
// backup). Sunshine loads it when it restarts, or when an app is saved from
// its web UI.
func (s *Server) handleSunshineAppAdd(w http.ResponseWriter, r *http.Request) {
	if s.Launcher == nil || s.Launcher.File == "" {
		writeError(w, http.StatusNotImplemented, "not_supported", "Sunshine's config directory was not found (see --sunshine-config)")
		return
	}
	backup, err := s.Launcher.Add()
	if err != nil {
		s.Log.Error("adding the Sunlight app to Sunshine", "file", s.Launcher.File, "err", err)
		writeError(w, http.StatusInternalServerError, "write_failed", "could not write "+s.Launcher.File+": "+err.Error())
		return
	}
	s.Log.Info("Sunlight app added to Sunshine's apps.json", "app", s.Launcher.Name, "file", s.Launcher.File, "backup", backup)
	writeJSON(w, http.StatusOK, map[string]any{"check": s.Launcher.Check(), "backup": backup, "restart_needed": true})
}

func (s *Server) sunshineAppCheck() sunshine.AppCheck {
	if s.Launcher == nil {
		l := sunshine.Launcher{Name: s.SunshineApp}
		return l.Check()
	}
	return s.Launcher.Check()
}
