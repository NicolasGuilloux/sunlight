package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/artwork"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/metadata"
	"github.com/NicolasGuilloux/sunlight/internal/overrides"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// ---------------------------------------------------------------------------
// Media (web UI): the SteamGridDB and IGDB games a game takes its artwork
// and metadata from, and the images chosen among what the sources offer.

// candidatesPerKind caps the SteamGridDB images listed per kind.
const candidatesPerKind = 40

// mediaSource is the state of one source in the media answer.
type mediaSource struct {
	Enabled bool   `json:"enabled"`
	Game    any    `json:"game,omitempty"`  // the game found (artwork.Game, metadata.Game)
	Error   string `json:"error,omitempty"` // why nothing is listed
}

// mediaIDs are the ids a game has without the user's choice.
type mediaIDs struct {
	SteamAppID    uint32 `json:"steam_appid,omitempty"`
	SteamGridDBID int    `json:"steamgriddb_id,omitempty"`
	IGDBID        uint64 `json:"igdb_id,omitempty"`
}

func (s *Server) sgdbEnabled() bool {
	return s.SteamGridDB != nil && s.SteamGridDB.APIKey() != ""
}

func (s *Server) igdbEnabled() bool { return s.IGDB != nil && s.IGDB.Enabled() }

func (s *Server) override(pid, id string) provider.Override {
	if s.Overrides == nil {
		return provider.Override{}
	}
	return s.Overrides.Override(pid, id)
}

// publicArtwork rewrites local files into URLs. Local files always come
// from the provider (see Registry.mergeArtwork), so they point at its copy.
func publicArtwork(g provider.Game, a provider.Artwork) provider.Artwork {
	base := "/v1/games/" + url.PathEscape(g.Provider) + "/" + url.PathEscape(g.ID) + "/artwork/"
	for _, k := range provider.ArtworkKinds {
		if provider.IsLocalArtwork(a.Get(k)) {
			a.Set(k, base+k+"?source=provider")
		}
	}
	return a
}

func errText(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, artwork.ErrNoMatch), errors.Is(err, metadata.ErrNoMatch):
		return "no matching game"
	}
	return err.Error()
}

// handleMedia lists what the sources offer for a game. The query
// parameters steamgriddb_id and igdb_id preview another game before it is
// saved (0: the automatic match).
func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	pid, id := r.PathValue("provider"), r.PathValue("id")
	p, ok := s.Providers.Get(pid)
	if !ok {
		writeError(w, http.StatusNotFound, "unknown_provider", "unknown provider "+strconv.Quote(pid))
		return
	}
	raw, err := p.Game(r.Context(), id)
	if err != nil {
		s.providerError(w, err)
		return
	}
	ov := s.override(pid, id)
	look := raw
	if ov.SteamGridDBID != 0 {
		look.SteamGridDBID = ov.SteamGridDBID
	}
	if ov.IGDBID != 0 {
		look.IGDBID = ov.IGDBID
	}
	q := r.URL.Query()
	if v := q.Get("steamgriddb_id"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "steamgriddb_id: want a number")
			return
		}
		look.SteamGridDBID = n
		if n == 0 {
			look.SteamGridDBID = raw.SteamGridDBID
		}
	}
	if v := q.Get("igdb_id"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "igdb_id: want a number")
			return
		}
		look.IGDBID = n
		if n == 0 {
			look.IGDBID = raw.IGDBID
		}
	}

	var cands []provider.ArtworkCandidate
	for _, k := range provider.ArtworkKinds {
		v := raw.Artwork.Get(k)
		if v == "" {
			continue
		}
		c := provider.ArtworkCandidate{Kind: k, URL: v, Source: "provider"}
		if provider.IsLocalArtwork(v) {
			c.Thumb = "/v1/games/" + url.PathEscape(pid) + "/" + url.PathEscape(id) + "/artwork/" + k + "?source=provider"
		}
		cands = append(cands, c)
	}

	sgdb := mediaSource{Enabled: s.sgdbEnabled()}
	igdb := mediaSource{Enabled: s.igdbEnabled()}
	var sgdbCands, igdbCands []provider.ArtworkCandidate
	var wg sync.WaitGroup
	if sgdb.Enabled {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			g, cs, err := s.SteamGridDB.Candidates(ctx, artwork.Lookup{GameID: look.SteamGridDBID, SteamAppID: look.SteamAppID, Name: look.Name}, candidatesPerKind)
			if g.ID != 0 {
				sgdb.Game = g
			}
			sgdb.Error, sgdbCands = errText(err), cs
		}()
	}
	if igdb.Enabled {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			g, cs, err := s.IGDB.Candidates(ctx, look)
			if g.ID != 0 {
				igdb.Game = g
			}
			igdb.Error, igdbCands = errText(err), cs
		}()
	}
	wg.Wait()
	cands = append(append(cands, sgdbCands...), igdbCands...)

	game, err := s.Providers.Game(r.Context(), pid, id, provider.GameOptions{})
	if err != nil {
		s.providerError(w, err)
		return
	}
	auto, err := s.Providers.Game(r.Context(), pid, id, provider.GameOptions{Automatic: true})
	if err != nil {
		s.providerError(w, err)
		return
	}
	if cands == nil {
		cands = []provider.ArtworkCandidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"game":        PublicGame(game),
		"automatic":   publicArtwork(auto, auto.Artwork),
		"override":    ov,
		"defaults":    mediaIDs{SteamAppID: raw.SteamAppID, SteamGridDBID: raw.SteamGridDBID, IGDBID: raw.IGDBID},
		"steamgriddb": sgdb,
		"igdb":        igdb,
		"candidates":  cands,
		"kinds":       provider.ArtworkKinds,
	})
}

// handleMediaSearch searches a source for games: ?source=steamgriddb|igdb&q=.
func (s *Server) handleMediaSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var res any
	var err error
	switch q.Get("source") {
	case "steamgriddb":
		if !s.sgdbEnabled() {
			writeError(w, http.StatusConflict, "not_configured", "no SteamGridDB API key is set")
			return
		}
		res, err = s.SteamGridDB.SearchGames(ctx, q.Get("q"))
	case "igdb":
		if !s.igdbEnabled() {
			writeError(w, http.StatusConflict, "not_configured", "no IGDB (Twitch) credentials are set")
			return
		}
		res, err = s.IGDB.SearchGames(ctx, q.Get("q"))
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "source: want steamgriddb or igdb")
		return
	}
	if errors.Is(err, artwork.ErrNoMatch) || errors.Is(err, metadata.ErrNoMatch) {
		res, err = []any{}, nil
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "source_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": res})
}

// handleMediaPut saves the user's choice for a game (the whole of it: zero
// fields go back to automatic).
func (s *Server) handleMediaPut(w http.ResponseWriter, r *http.Request) {
	if s.Overrides == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "media choices are disabled on this server")
		return
	}
	pid, id := r.PathValue("provider"), r.PathValue("id")
	p, ok := s.Providers.Get(pid)
	if !ok {
		writeError(w, http.StatusNotFound, "unknown_provider", "unknown provider "+strconv.Quote(pid))
		return
	}
	raw, err := p.Game(r.Context(), id)
	if err != nil {
		s.providerError(w, err)
		return
	}
	var o provider.Override
	if err := decodeStrict(r, &o, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body: "+err.Error())
		return
	}
	if err := overrides.Validate(o, raw.Artwork); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_media", err.Error())
		return
	}
	before := s.override(pid, id)
	if err := s.Overrides.Set(pid, id, o); err != nil {
		s.providerError(w, err)
		return
	}
	s.Log.Info("game media changed", "provider", pid, "id", id, "by", clientName(r))
	s.mediaChanged(w, r, pid, id, before.IGDBID != o.IGDBID)
}

// handleMediaRefresh looks the artwork and metadata of a game up again.
func (s *Server) handleMediaRefresh(w http.ResponseWriter, r *http.Request) {
	pid, id := r.PathValue("provider"), r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.Providers.Refresh(ctx, pid, id); err != nil {
		if errors.Is(err, provider.ErrUnknownProvider) || errors.Is(err, provider.ErrNotFound) {
			s.providerError(w, err)
			return
		}
		writeError(w, http.StatusBadGateway, "source_error", err.Error())
		return
	}
	s.mediaChanged(w, r, pid, id, true)
}

// mediaChanged answers with the game as clients now see it and tells them.
func (s *Server) mediaChanged(w http.ResponseWriter, r *http.Request, pid, id string, meta bool) {
	g, err := s.Providers.Game(r.Context(), pid, id, provider.GameOptions{})
	if err != nil {
		s.providerError(w, err)
		return
	}
	g = PublicGame(g)
	ref := events.GameRef{Provider: pid, ID: id, Name: g.Name}
	s.Events.Publish(events.ArtworkUpdated, artwork.ArtworkEvent{GameRef: ref, Artwork: g.Artwork})
	if meta {
		s.Events.Publish(events.MetadataUpdated, ref)
	}
	writeJSON(w, http.StatusOK, map[string]any{"game": g, "override": s.override(pid, id)})
}
