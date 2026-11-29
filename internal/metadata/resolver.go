// Package metadata completes the games of providers that know little about
// them (games added by hand, emulators): description, developers,
// publishers, release date, screenshots, genres as categories and game
// modes as tags, and fallback artwork. Sources are the Steam store (no key:
// by Steam app id, or by exact name) and IGDB (free Twitch credentials,
// every platform).
package metadata

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// ErrNoMatch means a source does not know the game.
var ErrNoMatch = errors.New("metadata: no matching game")

// ErrRateLimited pauses the background queue.
var ErrRateLimited = errors.New("metadata: rate limited")

// Source is one metadata service.
type Source interface {
	Name() string
	// Enabled is false while the source lacks credentials.
	Enabled() bool
	// Key identifies the lookup of g in lang, for the cache; "" means the
	// source cannot look g up.
	Key(g provider.Game, lang string) string
	// Lookup returns ErrNoMatch when the game is unknown.
	Lookup(ctx context.Context, g provider.Game, lang string) (provider.Enrichment, error)
}

// Cache stores results (see internal/cache).
type Cache interface {
	Get(key string, maxAge time.Duration, v any) (time.Time, bool)
	Put(key string, v any) error
}

// Resolver implements provider.MetadataEnricher over Sources, merged in
// order (the first source that has a field wins), with a memory and disk
// cache and a throttled background queue.
type Resolver struct {
	Sources []Source
	Cache   Cache
	Events  *events.Broker
	Log     *slog.Logger
	// TTL is how long results are kept, MissTTL how long "unknown" is
	// remembered. Defaults: 30 and 7 days.
	TTL, MissTTL time.Duration
	// Delay between two background lookups (default 1.5 s: the Steam store
	// allows about 200 requests per 5 minutes, shared with the Steam
	// provider).
	Delay time.Duration

	once   sync.Once
	mu     sync.Mutex
	mem    map[string]entry
	queued map[string]bool
	queue  chan job
}

type entry struct {
	E     provider.Enrichment `json:"e"`
	Miss  bool                `json:"miss,omitempty"`
	saved time.Time
}

type job struct {
	g    provider.Game
	lang string
}

func (r *Resolver) init() {
	r.once.Do(func() {
		if r.Log == nil {
			r.Log = slog.Default()
		}
		if r.TTL == 0 {
			r.TTL = 30 * 24 * time.Hour
		}
		if r.MissTTL == 0 {
			r.MissTTL = 7 * 24 * time.Hour
		}
		if r.Delay == 0 {
			r.Delay = 1500 * time.Millisecond
		}
		r.mem = map[string]entry{}
		r.queued = map[string]bool{}
		r.queue = make(chan job, 4096)
	})
}

// Enabled implements the registry's switch: off when no source is usable.
func (r *Resolver) Enabled() bool {
	for _, s := range r.Sources {
		if s.Enabled() {
			return true
		}
	}
	return false
}

func cacheKey(s Source, k string) string { return "metadata/" + s.Name() + "/" + k }

// lookupCached returns the stored entry of a source; fresh is false when it
// must be looked up again.
func (r *Resolver) lookupCached(key string) (e entry, found, fresh bool) {
	r.mu.Lock()
	e, found = r.mem[key]
	r.mu.Unlock()
	if !found && r.Cache != nil {
		var de entry
		if saved, ok := r.Cache.Get(key, 0, &de); ok {
			de.saved = saved
			e, found = de, true
			r.mu.Lock()
			r.mem[key] = de
			r.mu.Unlock()
		}
	}
	if !found {
		return e, false, false
	}
	ttl := r.TTL
	if e.Miss {
		ttl = r.MissTTL
	}
	return e, true, e.saved.IsZero() || time.Since(e.saved) <= ttl
}

func (r *Resolver) store(key string, e entry) {
	e.saved = time.Now()
	r.mu.Lock()
	r.mem[key] = e
	r.mu.Unlock()
	if r.Cache != nil {
		if err := r.Cache.Put(key, e); err != nil {
			r.Log.Debug("metadata cache", "err", err)
		}
	}
}

// Cached implements provider.MetadataEnricher.
func (r *Resolver) Cached(g provider.Game, lang string) (provider.Enrichment, bool) {
	r.init()
	var parts []provider.Enrichment
	complete := true
	for _, s := range r.Sources {
		if !s.Enabled() {
			continue
		}
		k := s.Key(g, lang)
		if k == "" {
			continue
		}
		e, found, fresh := r.lookupCached(cacheKey(s, k))
		if !found || !fresh {
			complete = false
		}
		if found && !e.Miss {
			parts = append(parts, e.E)
		}
	}
	return Merge(parts...), complete
}

// Resolve implements provider.MetadataEnricher. A failing source is logged
// and skipped; the error is returned only when every lookup failed.
func (r *Resolver) Resolve(ctx context.Context, g provider.Game, lang string) (provider.Enrichment, error) {
	return r.resolve(ctx, g, lang, false)
}

// Refresh implements provider.Refresher: every source looks the game up
// again, whatever the cache holds.
func (r *Resolver) Refresh(ctx context.Context, g provider.Game, lang string) error {
	e, err := r.resolve(ctx, g, lang, true)
	if err == nil && r.Events != nil && !e.Empty() {
		r.Events.Publish(events.MetadataUpdated, events.GameRef{Provider: g.Provider, ID: g.ID, Name: g.Name})
	}
	return err
}

func (r *Resolver) resolve(ctx context.Context, g provider.Game, lang string, force bool) (provider.Enrichment, error) {
	r.init()
	var parts []provider.Enrichment
	var firstErr error
	tried, failed := 0, 0
	for _, s := range r.Sources {
		if !s.Enabled() {
			continue
		}
		k := s.Key(g, lang)
		if k == "" {
			continue
		}
		key := cacheKey(s, k)
		e, found, fresh := r.lookupCached(key)
		if !found || !fresh || force {
			tried++
			res, err := s.Lookup(ctx, g, lang)
			switch {
			case errors.Is(err, ErrNoMatch):
				e, found = entry{Miss: true}, true
				r.store(key, e)
			case err != nil:
				failed++
				if firstErr == nil {
					firstErr = err
				}
				r.Log.Debug("metadata lookup", "source", s.Name(), "game", g.Name, "err", err)
				// Keep a stale copy when there is one.
			default:
				e, found = entry{E: res}, true
				r.store(key, e)
			}
		}
		if found && !e.Miss {
			parts = append(parts, e.E)
		}
	}
	if tried > 0 && failed == tried && len(parts) == 0 {
		return provider.Enrichment{}, firstErr
	}
	return Merge(parts...), nil
}

// Prefetch implements provider.MetadataEnricher.
func (r *Resolver) Prefetch(games []provider.Game, lang string) {
	r.init()
	for _, g := range games {
		k := g.Provider + "/" + g.ID + "/" + lang
		r.mu.Lock()
		if !r.queued[k] {
			select {
			case r.queue <- job{g, lang}:
				r.queued[k] = true
			default: // full: the next listing tries again
			}
		}
		r.mu.Unlock()
	}
}

// Run resolves queued games until ctx ends. A rate limit pauses it for 5
// minutes. Games that gained something send events.MetadataUpdated.
func (r *Resolver) Run(ctx context.Context) {
	r.init()
	for {
		var j job
		select {
		case <-ctx.Done():
			return
		case j = <-r.queue:
		}
		before, complete := r.Cached(j.g, j.lang)
		wait := r.Delay
		if complete {
			wait = 0 // resolved meanwhile (game page)
		} else {
			rctx, cancel := context.WithTimeout(ctx, time.Minute)
			after, err := r.Resolve(rctx, j.g, j.lang)
			cancel()
			switch {
			case ctx.Err() != nil:
				return
			case errors.Is(err, ErrRateLimited):
				r.Log.Warn("metadata source rate limited, pausing lookups for 5 minutes", "err", err)
				wait = 5 * time.Minute
			case err != nil:
				r.Log.Warn("metadata lookup", "provider", j.g.Provider, "id", j.g.ID, "err", err)
			case !after.Empty() && before.Empty() && r.Events != nil:
				r.Events.Publish(events.MetadataUpdated, events.GameRef{Provider: j.g.Provider, ID: j.g.ID, Name: j.g.Name})
			}
		}
		r.mu.Lock()
		delete(r.queued, j.g.Provider+"/"+j.g.ID+"/"+j.lang)
		r.mu.Unlock()
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}
}

// Merge combines results in priority order: details field by field,
// categories and tags from the first source that has some, artwork image by
// image.
func Merge(parts ...provider.Enrichment) provider.Enrichment {
	var out provider.Enrichment
	for _, p := range parts {
		out.Details = provider.MergeDetails(out.Details, p.Details)
		if len(out.Categories) == 0 {
			out.Categories = p.Categories
		}
		if len(out.Tags) == 0 {
			out.Tags = p.Tags
		}
		out.Artwork = out.Artwork.Merge(p.Artwork)
	}
	return out
}
