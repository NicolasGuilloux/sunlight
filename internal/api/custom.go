package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/custom"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// ---------------------------------------------------------------------------
// Local artwork

// PublicGame rewrites artwork stored as local file paths into the URL that
// serves them.
func PublicGame(g provider.Game) provider.Game {
	base := "/v1/games/" + url.PathEscape(g.Provider) + "/" + url.PathEscape(g.ID) + "/artwork/"
	for _, k := range provider.ArtworkKinds {
		if provider.IsLocalArtwork(g.Artwork.Get(k)) {
			g.Artwork.Set(k, base+k)
		}
	}
	return g
}

func publicGames(gs []provider.Game) []provider.Game {
	for i := range gs {
		gs[i] = PublicGame(gs[i])
	}
	return gs
}

var imageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp",
	".gif": "image/gif", ".ico": "image/x-icon", ".bmp": "image/bmp", ".avif": "image/avif",
}

// handleArtwork serves an artwork file of a game. Only paths the provider
// returned for that game are served, and only images. ?source=provider
// serves the provider's own image, before the user's choice and the shared
// sources.
func (s *Server) handleArtwork(w http.ResponseWriter, r *http.Request) {
	var g provider.Game
	var err error
	if r.URL.Query().Get("source") == "provider" {
		p, ok := s.Providers.Get(r.PathValue("provider"))
		if !ok {
			writeError(w, http.StatusNotFound, "unknown_provider", "unknown provider")
			return
		}
		g, err = p.Game(r.Context(), r.PathValue("id"))
	} else {
		g, err = s.Providers.Game(r.Context(), r.PathValue("provider"), r.PathValue("id"), provider.GameOptions{})
	}
	if err != nil {
		s.providerError(w, err)
		return
	}
	path := g.Artwork.Get(r.PathValue("kind"))
	if path == "" {
		writeError(w, http.StatusNotFound, "not_found", "no such artwork")
		return
	}
	if !provider.IsLocalArtwork(path) {
		http.Redirect(w, r, path, http.StatusFound)
		return
	}
	ctype, ok := imageTypes[strings.ToLower(filepath.Ext(path))]
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "artwork is not an image file")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "artwork file not readable")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "not_found", "artwork is not a file")
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", st.ModTime(), f)
}

// ---------------------------------------------------------------------------
// Custom providers (web UI)

func (s *Server) customError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, custom.ErrUnknown):
		writeError(w, http.StatusNotFound, "unknown_provider", err.Error())
	case errors.Is(err, provider.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		writeError(w, http.StatusBadRequest, "invalid_definition", err.Error())
	}
}

func (s *Server) handleCustomList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"definitions": s.Custom.List(), "types": s.Custom.TypeList(), "forms": s.Custom.Forms()})
}

func (s *Server) handleCustomGet(w http.ResponseWriter, r *http.Request) {
	v, err := s.Custom.Get(r.PathValue("id"))
	if err != nil {
		s.customError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleCustomPut(w http.ResponseWriter, r *http.Request) {
	var def custom.Definition
	if err := decodeStrict(r, &def, 1<<20); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return
	}
	if def.ID == "" {
		def.ID = r.PathValue("id")
	}
	if def.ID != r.PathValue("id") {
		writeError(w, http.StatusBadRequest, "bad_request", "the id in the body does not match the URL")
		return
	}
	if !s.Custom.Is(def.ID) && s.isBuiltin(def.ID) {
		writeError(w, http.StatusConflict, "reserved", "this id belongs to a built-in provider")
		return
	}
	v, err := s.Custom.Put(def)
	if err != nil {
		s.customError(w, err)
		return
	}
	s.Log.Info("custom provider saved", "provider", def.ID, "by", clientName(r))
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) isBuiltin(id string) bool {
	_, ok := s.Providers.Get(id)
	return ok && !s.Custom.Is(id)
}

func (s *Server) handleCustomDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.Custom.Delete(r.PathValue("id")); err != nil {
		s.customError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCustomPreview(w http.ResponseWriter, r *http.Request) {
	var def custom.Definition
	if err := decodeStrict(r, &def, 1<<20); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return
	}
	res, err := s.Custom.Preview(r.Context(), def)
	if err != nil {
		s.customError(w, err)
		return
	}
	res.Games = publicGames(res.Games)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCustomGamePut(w http.ResponseWriter, r *http.Request) {
	var e custom.Entry
	if err := decodeStrict(r, &e, 256<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return
	}
	saved, err := s.Custom.PutGame(r.PathValue("id"), r.PathValue("game"), e)
	if err != nil {
		s.customError(w, err)
		return
	}
	s.Log.Info("game saved", "provider", r.PathValue("id"), "id", saved.ID, "by", clientName(r))
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleCustomGameDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.Custom.DeleteGame(r.PathValue("id"), r.PathValue("game")); err != nil {
		s.customError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleCustomEntry returns the saved entry of a game, to edit it.
func (s *Server) handleCustomEntry(w http.ResponseWriter, r *http.Request) {
	v, err := s.Custom.Get(r.PathValue("id"))
	if err != nil {
		s.customError(w, err)
		return
	}
	for _, e := range v.Definition.Games {
		id := e.ID
		if id == "" {
			id = custom.Slug(e.Name)
		}
		if id == r.PathValue("game") {
			e.ID = id
			writeJSON(w, http.StatusOK, e)
			return
		}
	}
	writeError(w, http.StatusNotFound, "not_found", "no entry for this game")
}

// ---------------------------------------------------------------------------
// MCP

// mcpAuth accepts an MCP token, or the web session (for testing from the
// UI). Clients are told where to get a token.
func (s *Server) mcpAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok, ok := s.Tokens.Check(bearer(r)); ok {
			if r.Method == http.MethodPost {
				s.Log.Debug("mcp request", "token", tok.Name, "addr", r.RemoteAddr)
			}
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := s.webSession(r); ok {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="sunlight-mcp"`)
		writeError(w, http.StatusUnauthorized, "unauthorized", "create an MCP token in the web UI (Settings > AI assistants) and send it as a bearer token")
	})
}

// MCPHTTPHandler serves MCP over plain HTTP, for clients that cannot accept
// the self-signed certificate of the main listener (most MCP clients). Only
// MCP tokens are accepted: the web session cookie is Secure and never sent
// here. Same LAN filter as the main listener; browser requests from another
// origin are refused (DNS rebinding).
func (s *Server) MCPHTTPHandler() http.Handler {
	if s.Log == nil {
		s.Log = slog.Default()
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				writeError(w, http.StatusForbidden, "forbidden", "cross-origin requests are not allowed")
				return
			}
		}
		tok, ok := s.Tokens.Check(bearer(r))
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sunlight-mcp"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "create an MCP token in the web UI (Settings > AI assistants) and send it as a bearer token")
			return
		}
		if r.Method == http.MethodPost {
			s.Log.Debug("mcp request", "token", tok.Name, "addr", r.RemoteAddr, "transport", "http")
		}
		s.MCP.ServeHTTP(w, r)
	}))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "the MCP endpoint is /mcp")
	})
	return s.recoverer(s.lanOnly(mux))
}

func (s *Server) handleTokenList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"tokens": s.Tokens.List(), "http_port": s.MCPHTTPPort})
}

func (s *Server) handleTokenCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if r.ContentLength != 0 {
		if err := decodeBody(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
			return
		}
	}
	tok, secret, err := s.Tokens.Create(body.Name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.Log.Info("mcp token created", "name", tok.Name, "by", clientName(r))
	writeJSON(w, http.StatusCreated, map[string]any{"token": tok, "secret": secret, "fingerprint": s.fingerprint(), "http_port": s.MCPHTTPPort})
}

func (s *Server) handleTokenRevoke(w http.ResponseWriter, r *http.Request) {
	if err := s.Tokens.Revoke(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	s.Log.Info("mcp token revoked", "id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}
