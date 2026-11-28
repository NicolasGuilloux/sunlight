// Package api serves the Sunlight HTTP JSON API (see COMPANION.md).
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/auth"
	"github.com/NicolasGuilloux/sunlight/internal/catalog"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/version"
)

// Info describes this instance for /v1/info and mDNS.
type Info struct {
	Name        string `json:"name"`
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"` // SHA-256 of the TLS certificate
	SunshineID  string `json:"sunshine_id,omitempty"`
}

// Server holds the API dependencies.
type Server struct {
	Stores []catalog.Store
	Auth   *auth.Manager
	Events *events.Broker
	Log    *slog.Logger
	Info   Info
	// AdminToken guards /v1/admin (also restricted to loopback).
	AdminToken string
	// Allowed lists the networks allowed to connect. Empty means private,
	// loopback and link-local addresses only.
	Allowed []*net.IPNet
	// AllowAny disables the network filter.
	AllowAny bool
	// Heartbeat is the SSE keep-alive period (default 15 s).
	Heartbeat time.Duration

	started time.Time
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	if s.Log == nil {
		s.Log = slog.Default()
	}
	if s.Heartbeat == 0 {
		s.Heartbeat = 15 * time.Second
	}
	s.started = time.Now()

	mux := http.NewServeMux()
	// Public.
	mux.HandleFunc("GET /v1/info", s.handleInfo)
	mux.HandleFunc("POST /v1/pair", s.handlePair)
	mux.HandleFunc("GET /v1/pair/{id}", s.handlePairStatus)
	// Paired clients.
	mux.Handle("GET /v1/games", s.authed(s.handleGames))
	mux.Handle("GET /v1/games/{store}/{id}", s.authed(s.handleGame))
	mux.Handle("POST /v1/games/{store}/{id}/install", s.authed(s.handleInstall))
	mux.Handle("POST /v1/games/{store}/{id}/uninstall", s.authed(s.handleUninstall))
	mux.Handle("GET /v1/downloads", s.authed(s.handleDownloads))
	mux.Handle("GET /v1/events", s.authed(s.handleEvents))
	mux.Handle("GET /v1/system", s.authed(s.handleSystem))
	mux.HandleFunc("/", notFound)
	return s.recoverer(s.lanOnly(mux))
}

// AdminHandler serves the local administration API. It is meant for a
// separate listener bound to 127.0.0.1, so the LAN port never exposes it; it
// additionally checks the peer is loopback and the admin token.
func (s *Server) AdminHandler() http.Handler {
	if s.Log == nil {
		s.Log = slog.Default()
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/admin/pairings", s.admin(s.handleAdminPairings))
	mux.Handle("POST /v1/admin/pairings/approve", s.admin(s.handleAdminApprove))
	mux.Handle("POST /v1/admin/pairings/{id}/deny", s.admin(s.handleAdminDeny))
	mux.Handle("GET /v1/admin/clients", s.admin(s.handleAdminClients))
	mux.Handle("DELETE /v1/admin/clients/{id}", s.admin(s.handleAdminRevoke))
	mux.HandleFunc("/", notFound)
	return s.recoverer(mux)
}

func notFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
}

// ---------------------------------------------------------------------------
// Middleware

func remoteIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip4 := ip.To4(); ip4 != nil {
		return ip4
	}
	return ip
}

// IsLAN reports whether ip is loopback, private (RFC 1918 / ULA) or link-local.
func IsLAN(ip net.IP) bool {
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

func (s *Server) lanOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.AllowAny {
			ip := remoteIP(r)
			ok := IsLAN(ip)
			for _, n := range s.Allowed {
				if n.Contains(ip) {
					ok = true
				}
			}
			if !ok {
				s.Log.Warn("rejected non-LAN client", "addr", r.RemoteAddr)
				writeError(w, http.StatusForbidden, "forbidden", "only LAN clients are allowed")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.Log.Error("panic in handler", "path", r.URL.Path, "panic", v)
				writeError(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type ctxKey struct{}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func (s *Server) authed(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := s.Auth.Authenticate(bearer(r))
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sunlight"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "pair this device first (POST /v1/pair)")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, c)))
	})
}

func (s *Server) admin(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := remoteIP(r)
		tok := r.Header.Get("X-Sunlight-Admin")
		if ip == nil || !ip.IsLoopback() || s.AdminToken == "" ||
			subtle.ConstantTimeCompare([]byte(tok), []byte(s.AdminToken)) != 1 {
			writeError(w, http.StatusForbidden, "forbidden", "admin API is local only")
			return
		}
		h(w, r)
	})
}

// ---------------------------------------------------------------------------
// Helpers

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	var e apiError
	e.Error.Code, e.Error.Message = code, msg
	writeJSON(w, status, e)
}

func (s *Server) storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, catalog.ErrInvalidID):
		writeError(w, http.StatusBadRequest, "invalid_id", err.Error())
	case errors.Is(err, catalog.ErrAlreadyInstalled):
		writeError(w, http.StatusConflict, "already_installed", err.Error())
	case errors.Is(err, catalog.ErrNotInstalled):
		writeError(w, http.StatusConflict, "not_installed", err.Error())
	case errors.Is(err, catalog.ErrBusy):
		writeError(w, http.StatusConflict, "busy", err.Error())
	case errors.Is(err, catalog.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "store_unavailable", err.Error())
	default:
		s.Log.Error("store error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}

func (s *Server) store(w http.ResponseWriter, name string) catalog.Store {
	for _, st := range s.Stores {
		if st.Name() == name {
			return st
		}
	}
	writeError(w, http.StatusNotFound, "unknown_store", fmt.Sprintf("unknown store %q", name))
	return nil
}

func decodeBody(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10))
	return dec.Decode(v)
}

// ---------------------------------------------------------------------------
// Public handlers

func (s *Server) storeNames() []string {
	names := make([]string, 0, len(s.Stores))
	for _, st := range s.Stores {
		names = append(names, st.Name())
	}
	return names
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	_, paired := s.Auth.Authenticate(bearer(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"name":        s.Info.Name,
		"id":          s.Info.ID,
		"version":     version.Version,
		"api_version": version.APIVersion,
		"stores":      s.storeNames(),
		"fingerprint": s.Info.Fingerprint,
		"sunshine_id": s.Info.SunshineID,
		"paired":      paired,
	})
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		PIN  string `json:"pin"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	req, err := s.Auth.StartPairing(body.Name, body.PIN, remoteIP(r).String())
	switch {
	case errors.Is(err, auth.ErrTooManyPending):
		writeError(w, http.StatusTooManyRequests, "too_many_requests", err.Error())
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.Log.Info("pairing requested: confirm the PIN shown on the device with `sunlight pair approve <PIN>`",
		"client", req.Name, "addr", req.Addr, "request", req.ID)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"pair_id":     req.ID,
		"expires_at":  req.ExpiresAt,
		"fingerprint": s.Info.Fingerprint,
	})
}

func (s *Server) handlePairStatus(w http.ResponseWriter, r *http.Request) {
	approved, token, clientID, err := s.Auth.PairStatus(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "unknown or expired pairing request")
		return
	}
	if !approved {
		writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "approved",
		"token":       token,
		"client_id":   clientID,
		"server_id":   s.Info.ID,
		"fingerprint": s.Info.Fingerprint,
	})
}

// ---------------------------------------------------------------------------
// Authenticated handlers

func (s *Server) handleGames(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	opts := catalog.ListOptions{Refresh: q.Get("refresh") == "true" || q.Get("refresh") == "1"}
	storeFilter := q.Get("store")
	installed := q.Get("installed")
	games := []catalog.Game{}
	for _, st := range s.Stores {
		if storeFilter != "" && st.Name() != storeFilter {
			continue
		}
		gs, err := st.Games(r.Context(), opts)
		if err != nil {
			s.storeError(w, err)
			return
		}
		for _, g := range gs {
			if (installed == "true" && !g.Installed) || (installed == "false" && g.Installed) {
				continue
			}
			games = append(games, g)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"games": games})
}

func (s *Server) handleGame(w http.ResponseWriter, r *http.Request) {
	st := s.store(w, r.PathValue("store"))
	if st == nil {
		return
	}
	g, err := st.Game(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) handleInstall(w http.ResponseWriter, r *http.Request) {
	st := s.store(w, r.PathValue("store"))
	if st == nil {
		return
	}
	c, _ := r.Context().Value(ctxKey{}).(auth.Client)
	s.Log.Info("install", "store", st.Name(), "id", r.PathValue("id"), "client", c.Name)
	d, err := st.Install(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, d)
}

func (s *Server) handleUninstall(w http.ResponseWriter, r *http.Request) {
	st := s.store(w, r.PathValue("store"))
	if st == nil {
		return
	}
	c, _ := r.Context().Value(ctxKey{}).(auth.Client)
	s.Log.Info("uninstall", "store", st.Name(), "id", r.PathValue("id"), "client", c.Name)
	if err := st.Uninstall(r.Context(), r.PathValue("id")); err != nil {
		s.storeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"store": st.Name(), "id": r.PathValue("id"), "state": catalog.StateUninstalling})
}

func (s *Server) downloads() []catalog.Download {
	out := []catalog.Download{}
	for _, st := range s.Stores {
		out = append(out, st.Downloads()...)
	}
	return out
}

func (s *Server) handleDownloads(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"downloads": s.downloads()})
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	libs := []catalog.Library{}
	stores := map[string]any{}
	for _, st := range s.Stores {
		l, err := st.Libraries(r.Context())
		if err != nil {
			s.Log.Warn("libraries", "store", st.Name(), "err", err)
		}
		libs = append(libs, l...)
		stores[st.Name()] = st.Status(r.Context())
	}
	host, _ := os.Hostname()
	writeJSON(w, http.StatusOK, map[string]any{
		"name":           s.Info.Name,
		"id":             s.Info.ID,
		"version":        version.Version,
		"api_version":    version.APIVersion,
		"platform":       runtime.GOOS + "/" + runtime.GOARCH,
		"hostname":       host,
		"uptime_seconds": int64(time.Since(s.started).Seconds()),
		"libraries":      libs,
		"stores":         stores,
	})
}

// handleEvents streams Server-Sent Events. The first event is a "snapshot"
// with the current downloads so clients can resync after a reconnect.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal", "streaming unsupported")
		return
	}
	ch, cancel := s.Events.Subscribe(64)
	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 3000\n\n")
	writeSSE(w, events.Event{Type: "snapshot", Time: time.Now().UTC(), Data: map[string]any{"downloads": s.downloads()}})
	flusher.Flush()

	tick := time.NewTicker(s.Heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			writeSSE(w, ev)
			flusher.Flush()
		case <-tick.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func writeSSE(w http.ResponseWriter, ev events.Event) {
	data, _ := json.Marshal(ev)
	if ev.ID != 0 {
		fmt.Fprintf(w, "id: %d\n", ev.ID)
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
}

// ---------------------------------------------------------------------------
// Admin handlers (loopback + admin token)

func (s *Server) handleAdminPairings(w http.ResponseWriter, r *http.Request) {
	p := s.Auth.Pending()
	if p == nil {
		p = []auth.PairRequest{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pairings": p})
}

func (s *Server) handleAdminApprove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PIN string `json:"pin"`
		ID  string `json:"id"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	c, err := s.Auth.Approve(body.PIN, body.ID)
	switch {
	case errors.Is(err, auth.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no pending request with this PIN")
	case errors.Is(err, auth.ErrAmbiguous):
		writeError(w, http.StatusConflict, "ambiguous", err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	default:
		s.Log.Info("client paired", "client", c.Name, "id", c.ID, "addr", c.Addr)
		c.TokenHash = ""
		writeJSON(w, http.StatusOK, c)
	}
}

func (s *Server) handleAdminDeny(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.Deny(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdminClients(w http.ResponseWriter, r *http.Request) {
	cs := s.Auth.Clients()
	sort.Slice(cs, func(i, j int) bool { return cs[i].CreatedAt.Before(cs[j].CreatedAt) })
	if cs == nil {
		cs = []auth.Client{}
	}
	for i := range cs {
		cs[i].TokenHash = "" // never expose, even hashed
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": cs})
}

func (s *Server) handleAdminRevoke(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.Revoke(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	s.Log.Info("client revoked", "id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}
