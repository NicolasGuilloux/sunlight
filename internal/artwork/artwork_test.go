package artwork

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/cache"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// fakeSGDB knows Steam app 570 and the non-Steam game "Super Mario World"
// (id 42, no icon).
type fakeSGDB struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeSGDB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.URL.Path+"?"+r.URL.RawQuery)
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer KEY" {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"success":false,"errors":["auth"]}`))
		return
	}
	ok := func(urls ...string) {
		var items []string
		for _, u := range urls {
			items = append(items, fmt.Sprintf(`{"id":1,"score":3,"url":%q,"thumb":"t"}`, u))
		}
		fmt.Fprintf(w, `{"success":true,"data":[%s]}`, strings.Join(items, ","))
	}
	p, q := r.URL.Path, r.URL.Query()
	if !strings.HasPrefix(p, "/search/") && !strings.HasPrefix(p, "/games/") && (q.Get("types") != "static" || q.Get("nsfw") != "false") {
		w.WriteHeader(http.StatusBadRequest) // animated or NSFW assets must never be asked for
		return
	}
	switch {
	case p == "/search/autocomplete/Super Mario World":
		w.Write([]byte(`{"success":true,"data":[{"id":7,"name":"Super Mario World 2"},{"id":42,"name":"super mario world"}]}`))
	case strings.HasPrefix(p, "/search/autocomplete/"):
		w.Write([]byte(`{"success":true,"data":[]}`))
	case p == "/games/id/42":
		w.Write([]byte(`{"success":true,"data":{"id":42,"name":"Super Mario World","release_date":658800000,"verified":true}}`))
	case p == "/games/steam/570":
		w.Write([]byte(`{"success":true,"data":{"id":5000,"name":"Dota 2"}}`))
	case strings.HasPrefix(p, "/grids/") && q.Get("styles") == "no_logo" && (q.Get("dimensions") != "600x900" || q.Get("humor") != "false"):
		w.WriteHeader(http.StatusBadRequest) // covers without logo are 600x900, non-humor
		return
	case (p == "/grids/steam/570" || p == "/grids/game/5000") && q.Get("styles") == "no_logo":
		ok("https://sgdb/570/clean.png")
	case p == "/grids/game/42" && q.Get("styles") == "no_logo":
		ok() // no cover without logo
	case p == "/grids/steam/570" && q.Get("dimensions") == "600x900":
		ok("https://sgdb/570/portrait.png", "https://sgdb/570/other.png")
	case p == "/grids/steam/570":
		ok("https://sgdb/570/header.png")
	case p == "/heroes/steam/570":
		ok("https://sgdb/570/hero.png")
	case p == "/logos/steam/570":
		ok("https://sgdb/570/logo.png")
	case p == "/icons/steam/570":
		ok("https://sgdb/570/icon.png")
	case p == "/grids/game/42", p == "/heroes/game/42", p == "/logos/game/42":
		ok("https://sgdb/42" + p)
	case p == "/icons/game/42":
		ok()
	case p == "/grids/steam/429":
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"success":false,"errors":["slow down"]}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"success":false,"errors":["Game not found"]}`))
	}
}

func newClient(t *testing.T) (*SteamGridDB, *fakeSGDB) {
	f := &fakeSGDB{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &SteamGridDB{Key: "KEY", BaseURL: srv.URL}, f
}

func TestSteamGridDBBySteamAppID(t *testing.T) {
	c, _ := newClient(t)
	a, err := c.Artwork(context.Background(), Lookup{SteamAppID: 570, Name: "ignored"})
	if err != nil {
		t.Fatal(err)
	}
	want := provider.Artwork{Portrait: "https://sgdb/570/portrait.png", PortraitClean: "https://sgdb/570/clean.png", Header: "https://sgdb/570/header.png",
		Hero: "https://sgdb/570/hero.png", Logo: "https://sgdb/570/logo.png", Icon: "https://sgdb/570/icon.png"}
	if a != want {
		t.Errorf("artwork %+v", a)
	}
}

func TestSteamGridDBByName(t *testing.T) {
	c, _ := newClient(t)
	a, err := c.Artwork(context.Background(), Lookup{Name: "Super Mario World"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Portrait != "https://sgdb/42/grids/game/42" || a.PortraitClean != "" || a.Logo == "" || a.Icon != "" {
		t.Errorf("artwork %+v", a)
	}
	if _, err := c.Artwork(context.Background(), Lookup{Name: "Nothing like it"}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown name: %v", err)
	}
	if _, err := c.Artwork(context.Background(), Lookup{SteamAppID: 1}); !errors.Is(err, ErrNoMatch) {
		t.Errorf("unknown app: %v", err)
	}
	c.Key = "bad"
	if _, err := c.Artwork(context.Background(), Lookup{SteamAppID: 570}); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Errorf("bad key: %v", err)
	}
}

func TestResolverCachesAndPrefetches(t *testing.T) {
	c, f := newClient(t)
	b := events.NewBroker()
	evs, cancelSub := b.Subscribe(16)
	defer cancelSub()
	dir := t.TempDir()
	r := &Resolver{Client: c, Cache: &cache.Dir{Path: dir}, Events: b, Delay: time.Millisecond,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	dota := provider.Game{Provider: "steam", ID: "570", Name: "Dota 2", SteamAppID: 570}
	unknown := provider.Game{Provider: "emu", ID: "x", Name: "Nothing like it"}

	if _, ok := r.Cached(dota); ok {
		t.Fatal("cached before any lookup")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)
	r.Prefetch([]provider.Game{dota, unknown, dota})

	ev := <-evs
	if ev.Type != events.ArtworkUpdated || ev.Data.(ArtworkEvent).ID != "570" {
		t.Fatalf("event %+v", ev)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, ok1 := r.Cached(dota)
		_, ok2 := r.Cached(unknown)
		if ok1 && ok2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("prefetch did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if a, _ := r.Cached(unknown); !a.Empty() {
		t.Errorf("unknown game got artwork %+v", a)
	}
	f.mu.Lock()
	n := len(f.calls)
	f.mu.Unlock()
	if n != 6+1 { // six asset kinds for 570, one search for the unknown game
		t.Errorf("%d requests: %v", n, f.calls)
	}

	// A new resolver reads the disk cache without any request.
	r2 := &Resolver{Client: c, Cache: &cache.Dir{Path: dir}}
	if a, ok := r2.Cached(dota); !ok || a.Hero != "https://sgdb/570/hero.png" {
		t.Errorf("disk cache: %+v %v", a, ok)
	}
	// Steam games share their artwork across providers.
	if Key(provider.Game{Provider: "emu", ID: "y", SteamAppID: 570}) != Key(dota) {
		t.Error("key not shared by app id")
	}
}

func TestResolverDoesNotCacheErrors(t *testing.T) {
	c, _ := newClient(t)
	r := &Resolver{Client: c, Cache: &cache.Dir{Path: t.TempDir()}}
	g := provider.Game{Provider: "steam", ID: "429", SteamAppID: 429}
	var he *HTTPError
	if _, err := r.Resolve(context.Background(), g); !errors.As(err, &he) || he.Status != 429 {
		t.Fatalf("want HTTP 429, got %v", err)
	}
	if _, ok := r.Cached(g); ok {
		t.Error("error cached")
	}
}

func TestSteamGridDBCandidates(t *testing.T) {
	c, _ := newClient(t)
	g, cs, err := c.Candidates(context.Background(), Lookup{GameID: 42, SteamAppID: 570}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if g.ID != 42 || g.Name != "Super Mario World" || g.Year != 1990 || !g.Verified {
		t.Errorf("game %+v", g)
	}
	kinds := map[string]int{}
	for _, c := range cs {
		kinds[c.Kind]++
		if c.Source != "steamgriddb" || c.Thumb != "t" {
			t.Errorf("candidate %+v", c)
		}
	}
	// The pinned id wins over the Steam app id; game 42 has no icon and no
	// cover without logo.
	if kinds["portrait"] != 1 || kinds["portrait_clean"] != 0 || kinds["header"] != 1 || kinds["hero"] != 1 || kinds["logo"] != 1 || kinds["icon"] != 0 {
		t.Errorf("kinds %v", kinds)
	}
	res, err := c.SearchGames(context.Background(), "Super Mario World")
	if err != nil || len(res) != 2 || res[1].ID != 42 {
		t.Errorf("search %+v %v", res, err)
	}
	if k := Key(provider.Game{Provider: "steam", ID: "570", SteamAppID: 570, SteamGridDBID: 42}); k != "steamgriddb/game/42" {
		t.Errorf("key %s", k)
	}
}

// TestSteamGridDBNoLogo checks the request of covers without logo: static,
// safe 600x900 grids of the no_logo style, and only that kind asks for it.
func TestSteamGridDBNoLogo(t *testing.T) {
	c, f := newClient(t)
	_, cs, err := c.Candidates(context.Background(), Lookup{SteamAppID: 570}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var clean []string
	for _, c := range cs {
		if c.Kind == "portrait_clean" {
			clean = append(clean, c.URL)
		}
	}
	if len(clean) != 1 || clean[0] != "https://sgdb/570/clean.png" {
		t.Errorf("portrait_clean candidates %v", clean)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.calls {
		path, raw, _ := strings.Cut(call, "?")
		q, _ := url.ParseQuery(raw)
		if q.Get("styles") == "" {
			continue
		}
		n++
		if path != "/grids/game/5000" || q.Get("styles") != "no_logo" || q.Get("dimensions") != "600x900" ||
			q.Get("types") != "static" || q.Get("nsfw") != "false" || q.Get("humor") != "false" {
			t.Errorf("no_logo request %s", call)
		}
	}
	if n != 1 {
		t.Errorf("%d styled requests: %v", n, f.calls)
	}
}

// TestResolverRefreshesOldEntries: artwork cached before portrait_clean
// existed is served at once, then fetched again in the background.
func TestResolverRefreshesOldEntries(t *testing.T) {
	c, _ := newClient(t)
	b := events.NewBroker()
	evs, cancelSub := b.Subscribe(16)
	defer cancelSub()
	dc := &cache.Dir{Path: t.TempDir()}
	dota := provider.Game{Provider: "steam", ID: "570", Name: "Dota 2", SteamAppID: 570}
	old := struct {
		Artwork provider.Artwork `json:"artwork"`
	}{provider.Artwork{Portrait: "https://old/p.png"}}
	if err := dc.Put(Key(dota), old); err != nil {
		t.Fatal(err)
	}
	r := &Resolver{Client: c, Cache: dc, Events: b, Delay: time.Millisecond,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if a, ok := r.Cached(dota); !ok || a.Portrait != "https://old/p.png" {
		t.Fatalf("old entry not served: %+v %v", a, ok)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)
	select {
	case ev := <-evs:
		if a := ev.Data.(ArtworkEvent).Artwork; a.PortraitClean != "https://sgdb/570/clean.png" {
			t.Errorf("refreshed artwork %+v", a)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("old entry not refreshed")
	}
	// The new entry is current: a new resolver does not queue it again.
	r2 := &Resolver{Client: c, Cache: dc}
	if a, ok := r2.Cached(dota); !ok || a.PortraitClean == "" {
		t.Errorf("disk cache after refresh: %+v %v", a, ok)
	}
	r2.mu.Lock()
	queued := len(r2.queue)
	r2.mu.Unlock()
	if queued != 0 {
		t.Errorf("current entry queued again")
	}
}
