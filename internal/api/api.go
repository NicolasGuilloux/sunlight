// Package api serves the Sunlight HTTP JSON API (see COMPANION.md).
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/activity"
	"github.com/NicolasGuilloux/sunlight/internal/artwork"
	"github.com/NicolasGuilloux/sunlight/internal/auth"
	"github.com/NicolasGuilloux/sunlight/internal/custom"
	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/marks"
	"github.com/NicolasGuilloux/sunlight/internal/metadata"
	"github.com/NicolasGuilloux/sunlight/internal/overrides"
	"github.com/NicolasGuilloux/sunlight/internal/prompt"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/ready"
	"github.com/NicolasGuilloux/sunlight/internal/session"
	"github.com/NicolasGuilloux/sunlight/internal/settings"
	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
	"github.com/NicolasGuilloux/sunlight/internal/version"
	"github.com/NicolasGuilloux/sunlight/internal/web"
)

// Info describes this instance for /v1/info and mDNS.
type Info struct {
	Name        string `json:"name"`
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"` // SHA-256 of the TLS certificate
	SunshineID  string `json:"sunshine_id,omitempty"`
}

// Identity is the certificate the HTTPS server presents (optional, see
// Server.TLS): it may change at run time.
type Identity interface {
	Fingerprint() string // SHA-256 of the certificate DER
	Kind() string        // "sunshine" or "sunlight"
}

// Sessions is what the API needs from the session manager.
type Sessions interface {
	Sessions() []session.Session
	PendingLaunch() (session.Pending, bool)
	RequestLaunchFor(ctx context.Context, providerID, id, client string, ttl time.Duration) (session.Pending, error)
	CancelLaunch(providerID, id string) (session.Pending, bool)
	StopGame(ctx context.Context, providerID, id string) (int, error)
}

// Server holds the API dependencies.
type Server struct {
	Providers *provider.Registry
	Sessions  Sessions // optional: launch and stop are disabled without it
	// History is the play history (optional).
	History *activity.Store
	// Marks keeps favorite and hidden games (optional).
	Marks *marks.Store
	// Prompts are the questions providers ask during operations (optional).
	Prompts *prompt.Manager
	// Overrides keeps the media the user chose per game (optional), among
	// what SteamGridDB and IGDB offer (both optional).
	Overrides   *overrides.Store
	SteamGridDB *artwork.SteamGridDB
	IGDB        *metadata.IGDB
	// SunshineApp is the name of the generic Sunshine app whose command is
	// `sunlight launch` (returned by the launch endpoint).
	SunshineApp string
	// Launcher checks that Sunshine has that app, and adds it when the user
	// asks from the web UI (optional).
	Launcher *sunshine.Launcher
	Auth     *auth.Manager
	// TLS is the served certificate; Info.Fingerprint is used without it.
	TLS Identity
	// Sunshine lists the Moonlight clients paired with Sunshine: a request
	// whose TLS client certificate is one of them is authenticated as that
	// device, without a token (optional).
	Sunshine *sunshine.Devices
	// SunshineHealth reports whether Sunshine works and restarts it
	// (optional: GET /v1/sunshine and the restart answer 501 without it).
	SunshineHealth *sunshine.Health
	Events         *events.Broker
	// Language is the default language of hints and prompts (--language),
	// for clients that ask for none.
	Language string
	Log      *slog.Logger
	Info     Info
	// AdminToken guards /v1/admin (also restricted to loopback).
	AdminToken string
	// Allowed lists the networks allowed to connect. Empty means private,
	// loopback and link-local addresses only.
	Allowed []*net.IPNet
	// AllowAny disables the network filter.
	AllowAny bool
	// Heartbeat is the SSE keep-alive period (default 15 s).
	Heartbeat time.Duration
	// Web enables the web UI and its administrator sessions (optional).
	Web *web.Auth
	// Logs returns the recent log lines shown in the web UI (optional).
	Logs func() []string
	// Settings is the effective configuration shown in the web UI, secrets
	// redacted (optional). Called on every request: some values change at
	// run time.
	Settings func() any
	// Services holds the API keys editable from the web UI (optional).
	Services *settings.Store
	// Custom manages the custom providers (optional): games added by hand,
	// emulators, providers sent over MCP.
	Custom *custom.Manager
	// MCP serves AI assistants on /mcp, with Tokens (optional).
	MCP    http.Handler
	Tokens *web.Tokens
	// MCPHTTPPort is the port of the plain HTTP MCP listener (see
	// MCPHTTPHandler), shown in the web UI; 0 when there is none.
	MCPHTTPPort int
	// Ready keeps the reference images of image ready probes (optional:
	// the ready endpoints need it and Overrides). ReadyTimeout is the
	// server's default detection deadline, shown in the web UI.
	Ready        *ready.Store
	ReadyTimeout time.Duration
	// OpenDisplay opens the PC's screen for the web UI captures (default
	// display.Open; tests replace it).
	OpenDisplay func() (display.Display, error)

	grabsMu sync.Mutex
	grabs   map[string]grab

	started time.Time

	revokeOnce sync.Once
	streamsMu  sync.Mutex
	streams    map[string]map[chan struct{}]struct{} // client id -> open SSE streams
}

// trackStream registers an SSE stream of a paired client; the returned
// channel is closed when the client is revoked.
func (s *Server) trackStream(clientID string) (<-chan struct{}, func()) {
	ch := make(chan struct{})
	s.streamsMu.Lock()
	if s.streams == nil {
		s.streams = map[string]map[chan struct{}]struct{}{}
	}
	if s.streams[clientID] == nil {
		s.streams[clientID] = map[chan struct{}]struct{}{}
	}
	s.streams[clientID][ch] = struct{}{}
	s.streamsMu.Unlock()
	return ch, func() {
		s.streamsMu.Lock()
		delete(s.streams[clientID], ch)
		if len(s.streams[clientID]) == 0 {
			delete(s.streams, clientID)
		}
		s.streamsMu.Unlock()
	}
}

// closeStreams ends the event streams of a revoked client, so it
// reconnects and gets a 401 at once.
func (s *Server) closeStreams(clientID string) {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	for ch := range s.streams[clientID] {
		close(ch)
	}
	delete(s.streams, clientID)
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
	s.revokeOnce.Do(func() {
		s.Auth.OnRevoke(s.closeStreams)
		if s.Sunshine != nil {
			s.Sunshine.OnRemove(func(id string) {
				s.Log.Info("device unpaired in Sunshine: access removed", "id", id)
				s.closeStreams(id)
			})
		}
	})

	mux := http.NewServeMux()
	// Public.
	mux.HandleFunc("GET /v1/info", s.handleInfo)
	mux.HandleFunc("POST /v1/pair", s.handlePair)
	mux.HandleFunc("GET /v1/pair/{id}", s.handlePairStatus)
	mux.HandleFunc("DELETE /v1/pair", s.handleUnpair)
	mux.HandleFunc("DELETE /v1/pair/{id}", s.handlePairCancel)
	// Paired clients.
	mux.Handle("GET /v1/me", s.authed(s.handleMe))
	mux.Handle("GET /v1/providers", s.authed(s.handleProviders))
	mux.Handle("GET /v1/games", s.authed(s.handleGames))
	mux.Handle("GET /v1/categories", s.authed(s.handleCategories))
	mux.Handle("GET /v1/shortcuts", s.authed(s.handleShortcuts))
	mux.Handle("GET /v1/games/{provider}/{id}", s.authed(s.handleGame))
	mux.Handle("GET /v1/games/{provider}/{id}/artwork/{kind}", s.authed(s.handleArtwork))
	mux.Handle("POST /v1/games/{provider}/{id}/install", s.authed(s.handleInstall))
	mux.Handle("POST /v1/games/{provider}/{id}/uninstall", s.authed(s.handleUninstall))
	mux.Handle("POST /v1/games/{provider}/{id}/cancel", s.authed(s.handleCancel))
	mux.Handle("POST /v1/games/{provider}/{id}/pause", s.authed(s.handlePause))
	mux.Handle("POST /v1/games/{provider}/{id}/resume", s.authed(s.handleResume))
	mux.Handle("POST /v1/games/{provider}/{id}/update", s.authed(s.handleUpdate))
	mux.Handle("POST /v1/games/{provider}/{id}/launch", s.authed(s.handleLaunch))
	mux.Handle("DELETE /v1/games/{provider}/{id}/launch", s.authed(s.handleCancelLaunch))
	mux.Handle("POST /v1/games/{provider}/{id}/stop", s.authed(s.handleStop))
	mux.Handle("GET /v1/sessions", s.authed(s.handleSessions))
	mux.Handle("GET /v1/activity", s.authed(s.handleActivity))
	mux.Handle("POST /v1/games/{provider}/{id}/favorite", s.authed(s.handleMark("favorite", true)))
	mux.Handle("DELETE /v1/games/{provider}/{id}/favorite", s.authed(s.handleMark("favorite", false)))
	mux.Handle("POST /v1/games/{provider}/{id}/hidden", s.authed(s.handleMark("hidden", true)))
	mux.Handle("DELETE /v1/games/{provider}/{id}/hidden", s.authed(s.handleMark("hidden", false)))
	mux.Handle("GET /v1/downloads", s.authed(s.handleDownloads))
	mux.Handle("GET /v1/events", s.authed(s.handleEvents))
	mux.Handle("GET /v1/system", s.authed(s.handleSystem))
	mux.Handle("GET /v1/libraries", s.authed(s.handleLibraries))
	mux.Handle("GET /v1/sunshine", s.authed(s.handleSunshine))
	mux.Handle("POST /v1/sunshine/restart", s.authed(s.handleSunshineRestart))
	mux.Handle("GET /v1/prompts", s.authed(s.handlePrompts))
	mux.Handle("GET /v1/prompts/{id}", s.authed(s.handlePrompt))
	mux.Handle("POST /v1/prompts/{id}/answer", s.authed(s.handlePromptAnswer))
	mux.Handle("POST /v1/prompts/{id}/cancel", s.authed(s.handlePromptCancel))
	if s.Web != nil {
		// Web UI: static files, login, and the administration a paired
		// device cannot do (pairings, devices, logs, settings).
		mux.Handle("GET /{$}", web.Static())
		mux.Handle("GET /assets/", web.Static())
		mux.HandleFunc("POST /v1/web/login", s.handleWebLogin)
		mux.HandleFunc("POST /v1/web/logout", s.handleWebLogout)
		mux.Handle("GET /v1/web/session", s.webOnly(s.handleWebSession))
		mux.Handle("POST /v1/web/password", s.webOnly(s.handleWebPassword))
		mux.Handle("GET /v1/manage/pairings", s.webOnly(s.handleAdminPairings))
		mux.Handle("POST /v1/manage/pairings/approve", s.webOnly(s.handleAdminApprove))
		mux.Handle("POST /v1/manage/pairings/{id}/deny", s.webOnly(s.handleAdminDeny))
		mux.Handle("GET /v1/manage/clients", s.webOnly(s.handleAdminClients))
		mux.Handle("DELETE /v1/manage/clients/{id}", s.webOnly(s.handleAdminRevoke))
		mux.Handle("GET /v1/manage/logs", s.webOnly(s.handleLogs))
		mux.Handle("GET /v1/manage/settings", s.webOnly(s.handleSettings))
		mux.Handle("GET /v1/manage/sunshine/app", s.webOnly(s.handleSunshineApp))
		mux.Handle("POST /v1/manage/sunshine/app", s.webOnly(s.handleSunshineAppAdd))
		mux.Handle("GET /v1/manage/games/{provider}/{id}/media", s.webOnly(s.handleMedia))
		mux.Handle("PUT /v1/manage/games/{provider}/{id}/media", s.webOnly(s.handleMediaPut))
		mux.Handle("POST /v1/manage/games/{provider}/{id}/media/refresh", s.webOnly(s.handleMediaRefresh))
		mux.Handle("GET /v1/manage/media/search", s.webOnly(s.handleMediaSearch))
		if s.Ready != nil && s.Overrides != nil {
			mux.Handle("GET /v1/manage/games/{provider}/{id}/ready", s.webOnly(s.handleReadyGet))
			mux.Handle("PUT /v1/manage/games/{provider}/{id}/ready", s.webOnly(s.handleReadyPut))
			mux.Handle("DELETE /v1/manage/games/{provider}/{id}/ready", s.webOnly(s.handleReadyDelete))
			mux.Handle("POST /v1/manage/games/{provider}/{id}/ready/test", s.webOnly(s.handleReadyTest))
			mux.Handle("POST /v1/manage/ready/grab", s.webOnly(s.handleReadyGrab))
			mux.Handle("POST /v1/manage/ready/upload", s.webOnly(s.handleReadyUpload))
			mux.Handle("POST /v1/manage/games/{provider}/{id}/ready/reference", s.webOnly(s.handleReadyReference))
			mux.Handle("GET /v1/manage/ready/images/{name}", s.webOnly(s.handleReadyImage))
		}
		if s.Services != nil {
			mux.Handle("GET /v1/manage/services", s.webOnly(s.handleServices))
			mux.Handle("PUT /v1/manage/services", s.webOnly(s.handleServicesPut))
		}
		if s.Custom != nil {
			mux.Handle("GET /v1/manage/providers", s.webOnly(s.handleCustomList))
			mux.Handle("POST /v1/manage/providers/preview", s.webOnly(s.handleCustomPreview))
			mux.Handle("GET /v1/manage/providers/{id}", s.webOnly(s.handleCustomGet))
			mux.Handle("PUT /v1/manage/providers/{id}", s.webOnly(s.handleCustomPut))
			mux.Handle("DELETE /v1/manage/providers/{id}", s.webOnly(s.handleCustomDelete))
			mux.Handle("POST /v1/manage/providers/{id}/games", s.webOnly(s.handleCustomGamePut))
			mux.Handle("GET /v1/manage/providers/{id}/games/{game}", s.webOnly(s.handleCustomEntry))
			mux.Handle("PUT /v1/manage/providers/{id}/games/{game}", s.webOnly(s.handleCustomGamePut))
			mux.Handle("DELETE /v1/manage/providers/{id}/games/{game}", s.webOnly(s.handleCustomGameDelete))
		}
		if s.Tokens != nil {
			mux.Handle("GET /v1/manage/mcp-tokens", s.webOnly(s.handleTokenList))
			mux.Handle("POST /v1/manage/mcp-tokens", s.webOnly(s.handleTokenCreate))
			mux.Handle("DELETE /v1/manage/mcp-tokens/{id}", s.webOnly(s.handleTokenRevoke))
		}
	}
	if s.MCP != nil && s.Tokens != nil {
		mux.Handle("/mcp", s.mcpAuth(s.MCP))
	}
	mux.HandleFunc("/", notFound)
	return s.recoverer(s.lanOnly(securityHeaders(mux)))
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
	mux.Handle("POST /v1/admin/web/password", s.admin(s.handleAdminWebPassword))
	if s.MCP != nil {
		// `sunlight mcp` on this machine bridges stdio to this endpoint.
		mux.Handle("POST /v1/admin/mcp", s.admin(s.MCP.ServeHTTP))
	}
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

// principal is who made a request: a paired device (token, or a client
// certificate paired with Sunshine) or a web UI session.
type principal struct {
	client   auth.Client
	sunshine bool // client is a Sunshine-paired device ("sunshine:<uuid>")
	web      *web.Session
}

func (p principal) name() string {
	if p.web != nil {
		return "web UI (" + p.web.Addr + ")"
	}
	return p.client.Name
}

// securityHeaders applies to every response; the CSP matters for the web UI
// (artwork comes from CDNs over HTTPS).
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' https: data:; media-src https:; "+
			"script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func unsafeMethod(m string) bool {
	return m != http.MethodGet && m != http.MethodHead && m != http.MethodOptions
}

// webSession returns the web session of the request cookie. For unsafe
// methods the CSRF header must match, so another site cannot drive the UI.
func (s *Server) webSession(r *http.Request) (*web.Session, bool) {
	if s.Web == nil {
		return nil, false
	}
	c, err := r.Cookie(web.CookieName)
	if err != nil {
		return nil, false
	}
	sess, ok := s.Web.Session(c.Value)
	if !ok {
		return nil, false
	}
	if unsafeMethod(r.Method) && !web.CheckCSRF(sess, r.Header.Get(web.CSRFHeader)) {
		return nil, false
	}
	return &sess, true
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// sunshineDevice returns the Sunshine-paired device whose certificate the
// client presented in the TLS handshake. Other certificates are ignored.
func (s *Server) sunshineDevice(r *http.Request) (auth.Client, bool) {
	if s.Sunshine == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return auth.Client{}, false
	}
	dev, ok := s.Sunshine.Lookup(r.TLS.PeerCertificates[0].Raw)
	if !ok {
		return auth.Client{}, false
	}
	return auth.Client{ID: dev.ID(), Name: dev.Name}, true
}

// device returns the paired device making the request: Sunshine pairing
// (client certificate) first, then the bearer token.
func (s *Server) device(r *http.Request) (principal, bool) {
	if c, ok := s.sunshineDevice(r); ok {
		return principal{client: c, sunshine: true}, true
	}
	if c, ok := s.Auth.Authenticate(bearer(r)); ok {
		return principal{client: c}, true
	}
	return principal{}, false
}

// authed accepts a paired device (Sunshine client certificate or bearer
// token) or a web UI session.
func (s *Server) authed(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.device(r)
		if !ok {
			if sess, ok := s.webSession(r); ok {
				p.web = sess
			}
		}
		if !ok && p.web == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sunlight"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "pair this device first (POST /v1/pair)")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// webOnly accepts web UI sessions only: they are the PC owner.
func (s *Server) webOnly(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := s.webSession(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "log in to the web UI first")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, principal{web: sess})))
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

func (s *Server) providerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, provider.ErrUnknownProvider):
		writeError(w, http.StatusNotFound, "unknown_provider", err.Error())
	case errors.Is(err, provider.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, provider.ErrInvalidID):
		writeError(w, http.StatusBadRequest, "invalid_id", err.Error())
	case errors.Is(err, provider.ErrAlreadyInstalled):
		writeError(w, http.StatusConflict, "already_installed", err.Error())
	case errors.Is(err, provider.ErrNotInstalled):
		writeError(w, http.StatusConflict, "not_installed", err.Error())
	case errors.Is(err, provider.ErrBusy):
		writeError(w, http.StatusConflict, "busy", err.Error())
	case errors.Is(err, provider.ErrNotRunning):
		writeError(w, http.StatusConflict, "not_running", err.Error())
	case errors.Is(err, provider.ErrNotDownloading):
		writeError(w, http.StatusConflict, "not_downloading", err.Error())
	case errors.Is(err, provider.ErrUnknownLibrary):
		writeError(w, http.StatusBadRequest, "unknown_library", err.Error())
	case errors.Is(err, provider.ErrNotSupported):
		writeError(w, http.StatusNotImplemented, "not_supported", err.Error())
	case errors.Is(err, provider.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "provider_unavailable", err.Error())
	default:
		s.Log.Error("provider error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}

func decodeBody(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10))
	return dec.Decode(v)
}

// decodeStrict decodes at most limit bytes and rejects unknown fields, so a
// misspelled setting is reported instead of ignored.
func decodeStrict(r *http.Request, v any, limit int64) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// ---------------------------------------------------------------------------
// Public handlers

// Features lists the additions made to API version 2 since it was
// published, so a client can tell what this server supports without a
// version bump (api_version only changes when something is renamed or
// removed). Never remove an entry.
var Features = []string{
	"cancel",            // POST /v1/games/{provider}/{id}/cancel, pause/resume/update, install {"library"}, capabilities
	"unpair",            // DELETE /v1/pair
	"release_date_iso",  // details.release_date_iso and details.release_year
	"activity",          // play history: game.activity, GET /v1/activity, activity.updated, /v1/games sort, limit, played, state
	"libraries",         // GET /v1/libraries, libraries used_bytes and disk_id
	"launch_options",    // launch {"timeout_seconds"}, "running" in the launch answer, DELETE .../launch, game.launch_cancelled
	"marks",             // favorite and hidden: game.favorite, game.hidden, POST|DELETE .../favorite and .../hidden, marks.updated, /v1/games favorite and hidden filters
	"pair_denied",       // GET /v1/pair/{id} error codes pair_denied, pair_expired, pair_not_found; SSE closed on revoke
	"pair_cancel",       // DELETE /v1/pair/{id}
	"shortcuts",         // built-in "system" provider (desktop, steam-bigpicture), game.kind, GET /v1/shortcuts, /v1/games kind filter
	"game_ready",        // event game.ready {session..., reason}, sessions ready, ready_at, ready_reason
	"game_ready_probes", // ready probes (fullscreen, window, image, log, command), reasons, detection, /v1/manage/games/{provider}/{id}/ready
	"localized_texts",   // download hints and prompts in the client's language (lang=, Accept-Language), hint_code
	"steamgriddb_id",    // game.steamgriddb_id: the SteamGridDB game the artwork comes from (also igdb_id, chosen from the web UI)
}

// FeatureSunshinePairing is listed in /v1/info features while Sunlight
// serves Sunshine's certificate and can read Sunshine's paired clients: a
// Moonlight-paired device then authenticates with its client certificate
// (GET /v1/me, tls_source, 409 sunshine_paired on DELETE /v1/pair).
const FeatureSunshinePairing = "sunshine_pairing"

// FeaturePrompts is listed in /v1/info features when providers can ask
// questions: GET /v1/prompts, GET /v1/prompts/{id}, POST .../answer and
// .../cancel, events prompt.created and prompt.closed, download.prompt_id.
const FeaturePrompts = "prompts"

// fingerprint is the SHA-256 of the certificate served now.
func (s *Server) fingerprint() string {
	if s.TLS != nil {
		return s.TLS.Fingerprint()
	}
	return s.Info.Fingerprint
}

func (s *Server) tlsSource() string {
	if s.TLS != nil {
		return s.TLS.Kind()
	}
	return "sunlight"
}

// sunshinePairing reports whether Sunshine-paired devices can authenticate.
func (s *Server) sunshinePairing() bool {
	return s.Sunshine != nil && s.tlsSource() == "sunshine" && s.Sunshine.Readable()
}

func (s *Server) features() []string {
	out := append([]string(nil), Features...)
	if s.sunshinePairing() {
		out = append(out, FeatureSunshinePairing)
	}
	if s.Prompts != nil {
		out = append(out, FeaturePrompts)
	}
	if s.SunshineHealth != nil {
		out = append(out, FeatureSunshineRestart)
	}
	return out
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	_, paired := s.device(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"name":        s.Info.Name,
		"id":          s.Info.ID,
		"version":     version.Version,
		"api_version": version.APIVersion,
		"features":    s.features(),
		"providers":   s.Providers.IDs(),
		"fingerprint": s.fingerprint(),
		"tls_source":  s.tlsSource(),
		"sunshine_id": s.Info.SunshineID,
		"paired":      paired,
	})
}

// handleMe tells a client how it is authenticated.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	p, _ := r.Context().Value(ctxKey{}).(principal)
	switch {
	case p.web != nil:
		writeJSON(w, http.StatusOK, map[string]any{"device": map[string]string{"id": "web", "name": p.name()}, "auth": "web"})
	case p.sunshine:
		writeJSON(w, http.StatusOK, map[string]any{"device": map[string]string{"id": p.client.ID, "name": p.client.Name}, "auth": "sunshine"})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"device": map[string]string{"id": p.client.ID, "name": p.client.Name}, "auth": "token"})
	}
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
	s.Events.Publish(events.PairingRequested, map[string]any{"id": req.ID, "name": req.Name, "expires_at": req.ExpiresAt})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"pair_id":     req.ID,
		"expires_at":  req.ExpiresAt,
		"fingerprint": s.fingerprint(),
	})
}

func (s *Server) handlePairStatus(w http.ResponseWriter, r *http.Request) {
	approved, token, clientID, err := s.Auth.PairStatus(r.PathValue("id"))
	switch {
	case errors.Is(err, auth.ErrPairDenied):
		writeError(w, http.StatusNotFound, "pair_denied", "the pairing request was rejected on the PC")
		return
	case errors.Is(err, auth.ErrPairExpired):
		writeError(w, http.StatusNotFound, "pair_expired", "the pairing request expired; start again")
		return
	case err != nil:
		writeError(w, http.StatusNotFound, "pair_not_found", "unknown pairing request")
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
		"fingerprint": s.fingerprint(),
	})
}

// handlePairCancel lets a client withdraw its own pending request: knowing
// the random request id is the authorization, as for GET /v1/pair/{id}.
func (s *Server) handlePairCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Auth.Cancel(id); err != nil {
		writeError(w, http.StatusNotFound, "pair_not_found", "no pending pairing request with this id")
		return
	}
	s.Log.Info("pairing request cancelled by the client", "request", id)
	w.WriteHeader(http.StatusNoContent)
}

// handleUnpair lets a paired device forget itself: it revokes the token it
// sends, and only that one (a device cannot revoke other devices).
func (s *Server) handleUnpair(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.sunshineDevice(r); ok {
		writeError(w, http.StatusConflict, "sunshine_paired", "this device is paired through Sunshine: unpair it in Sunshine")
		return
	}
	c, ok := s.Auth.Authenticate(bearer(r))
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sunlight"`)
		writeError(w, http.StatusUnauthorized, "unauthorized", "send the token of the device to unpair")
		return
	}
	if err := s.Auth.Revoke(c.ID); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	s.Log.Info("client unpaired itself", "client", c.Name, "id", c.ID)
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Authenticated handlers

func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"providers": s.Providers.Infos()})
}

// gameFilter reads ?provider=, ?installed=, ?category= and ?tag=
// (repeatable, all must match), ?q= (name search) and ?kind= (game by
// default, shortcut or all).
func (s *Server) gameFilter(w http.ResponseWriter, r *http.Request) (provider.Filter, bool) {
	q := r.URL.Query()
	f := provider.Filter{Provider: q.Get("provider"), Categories: q["category"], Tags: q["tag"], Query: q.Get("q"), Kind: q.Get("kind")}
	if !provider.ValidKind(f.Kind) {
		writeError(w, http.StatusBadRequest, "bad_request", "kind must be game, shortcut or all")
		return f, false
	}
	if f.Provider != "" {
		if _, ok := s.Providers.Get(f.Provider); !ok {
			writeError(w, http.StatusNotFound, "unknown_provider", fmt.Sprintf("unknown provider %q", f.Provider))
			return f, false
		}
	}
	f.Installed = boolParam(q.Get("installed"))
	f.Played = boolParam(q.Get("played"))
	f.Favorite = boolParam(q.Get("favorite"))
	f.Hidden = boolParam(q.Get("hidden"))
	for _, st := range q["state"] {
		f.States = append(f.States, provider.State(st))
	}
	return f, true
}

// boolParam reads true/1 and false/0; anything else means "not set".
func boolParam(v string) *bool {
	switch v {
	case "true", "1":
		t := true
		return &t
	case "false", "0":
		f := false
		return &f
	}
	return nil
}

func (s *Server) handleGames(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	opts := provider.ListOptions{Refresh: q.Get("refresh") == "true" || q.Get("refresh") == "1"}
	f, ok := s.gameFilter(w, r)
	if !ok {
		return
	}
	order := q.Get("sort")
	if order != "" && !provider.ValidSort(order) {
		writeError(w, http.StatusBadRequest, "bad_request", "sort must be name, recent, playtime, size or updated")
		return
	}
	limit, err := limitParam(q.Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	games, err := s.Providers.Games(r.Context(), f, opts)
	if err != nil {
		s.providerError(w, err)
		return
	}
	provider.SortGames(games, order)
	total := len(games)
	if limit > 0 && len(games) > limit {
		games = games[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"games": publicGames(games), "total": total})
}

// handleShortcuts lists the shortcuts (desktop, Steam Big Picture), sorted
// by name.
func (s *Server) handleShortcuts(w http.ResponseWriter, r *http.Request) {
	games, err := s.Providers.Games(r.Context(), provider.Filter{Kind: provider.KindShortcut}, provider.ListOptions{})
	if err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shortcuts": publicGames(games)})
}

// limitParam reads ?limit= (0 when absent).
func limitParam(v string) (int, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, errors.New("limit must be a positive number")
	}
	return n, nil
}

// handleActivity returns the play history: the most recent sessions.
func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := limitParam(q.Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if limit == 0 {
		limit = 50
	}
	out := []activity.Entry{}
	if s.History != nil {
		out = s.History.Recent(q.Get("provider"), q.Get("id"), limit)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

// handleMark sets or clears the favorite or hidden mark of a game, for every
// client of this PC.
func (s *Server) handleMark(which string, value bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Marks == nil {
			writeError(w, http.StatusNotImplemented, "not_supported", "marks are disabled on this server")
			return
		}
		pid, id := r.PathValue("provider"), r.PathValue("id")
		p, ok := s.Providers.Get(pid)
		if !ok {
			writeError(w, http.StatusNotFound, "unknown_provider", fmt.Sprintf("unknown provider %q", pid))
			return
		}
		g, err := p.Game(r.Context(), id)
		if err != nil {
			s.providerError(w, err)
			return
		}
		var fav, hidden *bool
		if which == "favorite" {
			fav = &value
		} else {
			hidden = &value
		}
		if err := s.Marks.Set(pid, id, fav, hidden); err != nil {
			s.providerError(w, err)
			return
		}
		g, err = s.Providers.Game(r.Context(), pid, id, provider.GameOptions{})
		if err != nil {
			s.providerError(w, err)
			return
		}
		out := MarksChange{GameRef: events.GameRef{Provider: pid, ID: id, Name: g.Name}, Favorite: g.Favorite, Hidden: g.Hidden}
		s.Events.Publish(events.MarksUpdated, out)
		writeJSON(w, http.StatusOK, out)
	}
}

// MarksChange is the answer of the mark endpoints and the payload of
// events.MarksUpdated.
type MarksChange struct {
	events.GameRef
	Favorite bool `json:"favorite"`
	Hidden   bool `json:"hidden"`
}

// handleCategories counts the categories and tags of the games matching the
// same filters as /v1/games.
func (s *Server) handleCategories(w http.ResponseWriter, r *http.Request) {
	f, ok := s.gameFilter(w, r)
	if !ok {
		return
	}
	games, err := s.Providers.Games(r.Context(), f, provider.ListOptions{})
	if err != nil {
		s.providerError(w, err)
		return
	}
	cats, tags := provider.Facets(games)
	writeJSON(w, http.StatusOK, map[string]any{"categories": cats, "tags": tags})
}

// textLanguage picks the language of the texts the server writes for
// people (download hints, prompts): ?lang=, then Accept-Language, then
// the server's --language (Server.Language), among the supported ones.
func (s *Server) textLanguage(r *http.Request) string {
	return i18n.Negotiate(r.URL.Query().Get("lang"), r.Header.Get("Accept-Language"), s.Language)
}

// language picks the metadata language: ?lang=, then Accept-Language.
func language(r *http.Request) string {
	if l := r.URL.Query().Get("lang"); l != "" {
		return l
	}
	al := r.Header.Get("Accept-Language")
	if al == "" {
		return ""
	}
	first, _, _ := strings.Cut(al, ",")
	first, _, _ = strings.Cut(first, ";")
	return strings.TrimSpace(first)
}

func (s *Server) handleGame(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	g, err := s.Providers.Game(r.Context(), r.PathValue("provider"), r.PathValue("id"), provider.GameOptions{
		Details:  q.Get("details") != "false" && q.Get("details") != "0",
		Language: language(r),
	})
	if err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, PublicGame(g))
}

func clientName(r *http.Request) string {
	p, _ := r.Context().Value(ctxKey{}).(principal)
	return p.name()
}

func (s *Server) handleInstall(w http.ResponseWriter, r *http.Request) {
	p, id := r.PathValue("provider"), r.PathValue("id")
	in, err := s.Providers.Installer(p)
	if err != nil {
		s.providerError(w, err)
		return
	}
	// Optional body: {"library": "<path from /v1/libraries>"}.
	var body struct {
		Library string `json:"library"`
	}
	if r.ContentLength != 0 {
		if err := decodeBody(r, &body); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
			return
		}
	}
	s.Log.Info("install", "provider", p, "id", id, "library", body.Library, "client", clientName(r))
	var d provider.Download
	if body.Library != "" {
		li, lerr := s.Providers.LibraryInstaller(p)
		if lerr != nil {
			s.providerError(w, lerr)
			return
		}
		d, err = li.InstallTo(r.Context(), id, body.Library)
	} else {
		d, err = in.Install(r.Context(), id)
	}
	if err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, d.Localized(s.textLanguage(r)))
}

func (s *Server) handleUninstall(w http.ResponseWriter, r *http.Request) {
	p, id := r.PathValue("provider"), r.PathValue("id")
	in, err := s.Providers.Installer(p)
	if err != nil {
		s.providerError(w, err)
		return
	}
	s.Log.Info("uninstall", "provider", p, "id", id, "client", clientName(r))
	if err := in.Uninstall(r.Context(), id); err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"provider": p, "id": id, "state": provider.StateUninstalling})
}

// handleCancel cancels an install: requested, queued, downloading or paused.
func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	p, id := r.PathValue("provider"), r.PathValue("id")
	c, err := s.Providers.Canceller(p)
	if err != nil {
		s.providerError(w, err)
		return
	}
	s.Log.Info("cancel install", "provider", p, "id", id, "client", clientName(r))
	d, err := c.Cancel(r.Context(), id)
	if err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, d.Localized(s.textLanguage(r)))
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	s.downloadAction(w, r, "pause", func(pa provider.Pauser) func(context.Context, string) (provider.Download, error) { return pa.Pause })
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	s.downloadAction(w, r, "resume", func(pa provider.Pauser) func(context.Context, string) (provider.Download, error) { return pa.Resume })
}

func (s *Server) downloadAction(w http.ResponseWriter, r *http.Request, what string,
	pick func(provider.Pauser) func(context.Context, string) (provider.Download, error)) {
	p, id := r.PathValue("provider"), r.PathValue("id")
	pa, err := s.Providers.Pauser(p)
	if err != nil {
		s.providerError(w, err)
		return
	}
	s.Log.Info(what+" download", "provider", p, "id", id, "client", clientName(r))
	d, err := pick(pa)(r.Context(), id)
	if err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, d.Localized(s.textLanguage(r)))
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	p, id := r.PathValue("provider"), r.PathValue("id")
	u, err := s.Providers.Updater(p)
	if err != nil {
		s.providerError(w, err)
		return
	}
	s.Log.Info("update", "provider", p, "id", id, "client", clientName(r))
	d, err := u.Update(r.Context(), id)
	if err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, d.Localized(s.textLanguage(r)))
}

// handleLaunch queues the game for the generic Sunshine app: the client then
// starts a stream of SunshineApp, whose command (`sunlight launch`) takes it.
func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	if s.Sessions == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "launching is disabled on this server")
		return
	}
	p, id := r.PathValue("provider"), r.PathValue("id")
	// Optional body: {"timeout_seconds": n}, how long the request waits for
	// the stream (10 s to 10 min, default 2 min).
	var body struct {
		TimeoutSeconds int `json:"timeout_seconds"`
	}
	if r.ContentLength != 0 {
		if err := decodeBody(r, &body); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
			return
		}
	}
	s.Log.Info("launch requested", "provider", p, "id", id, "client", clientName(r))
	pending, err := s.Sessions.RequestLaunchFor(r.Context(), p, id, clientName(r), time.Duration(body.TimeoutSeconds)*time.Second)
	if err != nil {
		s.providerError(w, err)
		return
	}
	// What already runs: Sunshine resumes a running app instead of starting
	// a new one, so the client must quit it before streaming the queued game.
	running := []session.Session{}
	for _, ss := range session.LocalizedList(s.Sessions.Sessions(), s.textLanguage(r)) {
		if ss.Provider != p || ss.GameID != id {
			running = append(running, ss)
		}
	}
	resp := map[string]any{
		"pending":      pending,
		"sunshine_app": s.SunshineApp,
		"running":      running,
	}
	// Without the app in Sunshine, the stream cannot start the game: say so
	// rather than letting the request expire.
	if s.Launcher != nil {
		if c := s.Launcher.Check(); c.Status == sunshine.AppMissing || c.Status == sunshine.AppWrongCommand {
			resp["sunshine_app_status"] = c.Status
			s.Log.Warn("launch queued, but Sunshine has no app running `sunlight launch`", "app", s.SunshineApp, "status", c.Status, "file", c.File)
		}
	}
	writeJSON(w, http.StatusAccepted, resp)
}

// handleCancelLaunch drops a queued launch the client gave up on, so a
// later stream of the Sunlight app does not start it.
func (s *Server) handleCancelLaunch(w http.ResponseWriter, r *http.Request) {
	if s.Sessions == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "launching is disabled on this server")
		return
	}
	p, id := r.PathValue("provider"), r.PathValue("id")
	pending, ok := s.Sessions.CancelLaunch(p, id)
	if !ok {
		writeError(w, http.StatusConflict, "not_pending", "no queued launch for this game")
		return
	}
	s.Log.Info("launch cancelled", "provider", p, "id", id, "client", clientName(r))
	writeJSON(w, http.StatusOK, map[string]any{"pending": pending})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if s.Sessions == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "launching is disabled on this server")
		return
	}
	p, id := r.PathValue("provider"), r.PathValue("id")
	if _, ok := s.Providers.Get(p); !ok {
		writeError(w, http.StatusNotFound, "unknown_provider", fmt.Sprintf("unknown provider %q", p))
		return
	}
	s.Log.Info("stop requested", "provider", p, "id", id, "client", clientName(r))
	n, err := s.Sessions.StopGame(r.Context(), p, id)
	if err != nil {
		s.providerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": p, "id": id, "stopped": n})
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"sessions": []session.Session{}}
	if s.Sessions != nil {
		out["sessions"] = session.LocalizedList(s.Sessions.Sessions(), s.textLanguage(r))
		if p, ok := s.Sessions.PendingLaunch(); ok {
			out["pending"] = p
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDownloads(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"downloads": provider.LocalizedDownloads(s.Providers.Downloads(), s.textLanguage(r))})
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	providers := map[string]any{}
	for _, p := range s.Providers.Providers() {
		providers[p.ID()] = p.Status(r.Context())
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
		"libraries":      s.Providers.Libraries(r.Context()),
		"providers":      providers,
	})
}

// Disk is a filesystem holding one or more libraries.
type Disk struct {
	ID         string   `json:"id"`
	TotalBytes int64    `json:"total_bytes"`
	FreeBytes  int64    `json:"free_bytes"`
	UsedBytes  int64    `json:"used_bytes"` // by the games of its libraries
	Libraries  []string `json:"libraries"`
}

// handleLibraries lists the install locations with their disk space, and
// the disks once each (several libraries can share a disk).
func (s *Server) handleLibraries(w http.ResponseWriter, r *http.Request) {
	libs := s.Providers.Libraries(r.Context())
	disks := []Disk{}
	index := map[string]int{}
	var total, free, used int64
	for _, l := range libs {
		if l.DiskID == "" {
			continue
		}
		i, ok := index[l.DiskID]
		if !ok {
			i = len(disks)
			index[l.DiskID] = i
			disks = append(disks, Disk{ID: l.DiskID, TotalBytes: l.TotalBytes, FreeBytes: l.FreeBytes})
			total += l.TotalBytes
			free += l.FreeBytes
		}
		disks[i].UsedBytes += l.UsedBytes
		disks[i].Libraries = append(disks[i].Libraries, l.Path)
		used += l.UsedBytes
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"libraries": libs, "disks": disks,
		"total_bytes": total, "free_bytes": free, "used_bytes": used,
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
	var revoked <-chan struct{}
	if p, _ := r.Context().Value(ctxKey{}).(principal); p.web == nil && p.client.ID != "" {
		var untrack func()
		revoked, untrack = s.trackStream(p.client.ID)
		defer untrack()
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 3000\n\n")
	lang := s.textLanguage(r)
	snap := map[string]any{"downloads": provider.LocalizedDownloads(s.Providers.Downloads(), lang), "sessions": []session.Session{}}
	if s.Sessions != nil {
		snap["sessions"] = session.LocalizedList(s.Sessions.Sessions(), lang)
	}
	if s.Prompts != nil {
		snap["prompts"] = prompt.LocalizedList(s.Prompts.List(), lang)
	}
	writeSSE(w, events.Event{Type: "snapshot", Time: time.Now().UTC(), Data: snap})
	flusher.Flush()

	tick := time.NewTicker(s.Heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-revoked:
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			writeSSE(w, localizeEvent(ev, lang))
			flusher.Flush()
		case <-tick.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// localizeEvent renders the texts of an event (download hints, prompts) in
// the subscriber's language.
func localizeEvent(ev events.Event, lang string) events.Event {
	switch d := ev.Data.(type) {
	case provider.Download:
		ev.Data = d.Localized(lang)
	case prompt.Created:
		ev.Data = prompt.Created{Prompt: d.Prompt.Localized(lang)}
	case prompt.Prompt:
		ev.Data = d.Localized(lang)
	case sunshine.Status:
		ev.Data = d.Localized(lang)
	case session.Session:
		ev.Data = d.Localized(lang)
	case session.ReadyEvent:
		d.Session = d.Session.Localized(lang)
		ev.Data = d
	}
	return ev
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
	out := map[string]any{"clients": cs}
	// Sunshine-paired devices are listed apart: they are read-only here
	// (unpaired in Sunshine), and older UIs only know "clients".
	if s.Sunshine != nil {
		devs := []sunshineDeviceView{}
		for _, d := range s.Sunshine.List() {
			devs = append(devs, sunshineDeviceView{ID: d.ID(), Name: d.Name, Enabled: d.Enabled, Source: "sunshine", ReadOnly: true})
		}
		out["sunshine_devices"] = devs
		out["sunshine_state"] = s.Sunshine.Path()
	}
	writeJSON(w, http.StatusOK, out)
}

// sunshineDeviceView is a Sunshine-paired device in the device lists.
type sunshineDeviceView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Source   string `json:"source"`
	ReadOnly bool   `json:"read_only"`
}

func (s *Server) handleAdminRevoke(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.PathValue("id"), "sunshine:") {
		writeError(w, http.StatusConflict, "sunshine_paired", "this device is paired through Sunshine: unpair it in Sunshine")
		return
	}
	if err := s.Auth.Revoke(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	s.Log.Info("client revoked", "id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}
