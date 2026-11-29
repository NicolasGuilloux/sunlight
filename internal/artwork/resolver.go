package artwork

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Cache stores resolved artwork (see internal/cache).
type Cache interface {
	Get(key string, maxAge time.Duration, v any) (time.Time, bool)
	Put(key string, v any) error
}

// Resolver implements provider.ArtworkSource on top of SteamGridDB, with a
// memory and disk cache and a throttled background queue, so listing a large
// library never waits for SteamGridDB nor floods it.
type Resolver struct {
	Client *SteamGridDB
	Cache  Cache
	Events *events.Broker
	Log    *slog.Logger
	// TTL is how long found artwork is kept, MissTTL how long "not on
	// SteamGridDB" is remembered. Defaults: 30 days and 7 days.
	TTL, MissTTL time.Duration
	// Delay is the pause between two background lookups (default 500 ms).
	Delay time.Duration

	once   sync.Once
	mu     sync.Mutex
	mem    map[string]entry
	queued map[string]bool
	queue  chan provider.Game
}

type entry struct {
	Artwork provider.Artwork `json:"artwork"`
	Miss    bool             `json:"miss,omitempty"`
	// V is the set of kinds the entry was fetched with (entryVersion); an
	// older found entry is served but refreshed, so a new kind fills in.
	V int `json:"v,omitempty"`
}

// entryVersion changes when assetKinds gains a kind (2: portrait_clean).
const entryVersion = 2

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
			r.Delay = 500 * time.Millisecond
		}
		r.mem = map[string]entry{}
		r.queued = map[string]bool{}
		r.queue = make(chan provider.Game, 4096)
	})
}

// Enabled reports whether a SteamGridDB key is configured; the registry
// ignores the resolver otherwise.
func (r *Resolver) Enabled() bool { return r.Client != nil && r.Client.APIKey() != "" }

// Key identifies the artwork of a game: shared by every provider when the
// game has a SteamGridDB or Steam app id, per provider game otherwise.
func Key(g provider.Game) string {
	if g.SteamGridDBID != 0 {
		return "steamgriddb/game/" + strconv.Itoa(g.SteamGridDBID)
	}
	if g.SteamAppID != 0 {
		return "steamgriddb/steam/" + strconv.FormatUint(uint64(g.SteamAppID), 10)
	}
	return "steamgriddb/" + g.Provider + "/" + g.ID
}

// Cached implements provider.ArtworkSource. A game known to be missing from
// SteamGridDB counts as cached (with no artwork), so it is not queued again.
func (r *Resolver) Cached(g provider.Game) (provider.Artwork, bool) {
	r.init()
	k := Key(g)
	r.mu.Lock()
	e, ok := r.mem[k]
	r.mu.Unlock()
	if ok {
		return e.Artwork, true
	}
	if r.Cache == nil {
		return provider.Artwork{}, false
	}
	var de entry
	saved, ok := r.Cache.Get(k, 0, &de)
	if !ok {
		return provider.Artwork{}, false
	}
	ttl := r.TTL
	if de.Miss {
		ttl = r.MissTTL
	}
	if time.Since(saved) > ttl || (!de.Miss && de.V < entryVersion) {
		// Stale: serve it, refresh in the background.
		r.mu.Lock()
		r.mem[k] = de
		r.mu.Unlock()
		r.enqueue(g, true)
		return de.Artwork, true
	}
	r.mu.Lock()
	r.mem[k] = de
	r.mu.Unlock()
	return de.Artwork, true
}

// Resolve implements provider.ArtworkSource.
func (r *Resolver) Resolve(ctx context.Context, g provider.Game) (provider.Artwork, error) {
	r.init()
	a, err := r.Client.Artwork(ctx, Lookup{GameID: g.SteamGridDBID, SteamAppID: g.SteamAppID, Name: g.Name})
	e := entry{Artwork: a, V: entryVersion}
	switch {
	case errors.Is(err, ErrNoMatch):
		e = entry{Miss: true, V: entryVersion}
	case err != nil:
		return provider.Artwork{}, err
	}
	k := Key(g)
	r.mu.Lock()
	r.mem[k] = e
	r.mu.Unlock()
	if r.Cache != nil {
		if err := r.Cache.Put(k, e); err != nil {
			r.Log.Debug("artwork cache", "err", err)
		}
	}
	return e.Artwork, nil
}

// Prefetch implements provider.ArtworkSource: the games are resolved by Run.
func (r *Resolver) Prefetch(games []provider.Game) {
	r.init()
	for _, g := range games {
		r.enqueue(g, false)
	}
}

func (r *Resolver) enqueue(g provider.Game, refresh bool) {
	k := Key(g)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.queued[k] {
		return
	}
	if _, known := r.mem[k]; known && !refresh {
		return
	}
	select {
	case r.queue <- g:
		r.queued[k] = true
	default: // queue full: the next listing will try again
	}
}

// Run resolves queued games one by one until ctx is cancelled. A rate limit
// or server error pauses the queue for a minute.
func (r *Resolver) Run(ctx context.Context) {
	r.init()
	for {
		var g provider.Game
		select {
		case <-ctx.Done():
			return
		case g = <-r.queue:
		}
		rctx, cancel := context.WithTimeout(ctx, time.Minute)
		a, err := r.Resolve(rctx, g)
		cancel()
		r.mu.Lock()
		delete(r.queued, Key(g))
		r.mu.Unlock()
		wait := r.Delay
		var he *HTTPError
		switch {
		case err == nil:
			if !a.Empty() {
				r.Events.Publish(events.ArtworkUpdated, ArtworkEvent{
					GameRef: events.GameRef{Provider: g.Provider, ID: g.ID, Name: g.Name}, Artwork: a,
				})
			}
		case ctx.Err() != nil:
			return
		case errors.As(err, &he) && (he.Status == 429 || he.Status >= 500):
			r.Log.Warn("steamgriddb unavailable, pausing artwork lookups", "err", err)
			wait = time.Minute
		default:
			r.Log.Warn("artwork lookup", "provider", g.Provider, "id", g.ID, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// ArtworkEvent is the payload of events.ArtworkUpdated.
type ArtworkEvent struct {
	events.GameRef
	Artwork provider.Artwork `json:"artwork"`
}
