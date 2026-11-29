package provider

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

type testProvider struct {
	id    string
	games []Game
}

func (p *testProvider) ID() string   { return p.id }
func (p *testProvider) Name() string { return p.id }
func (p *testProvider) Games(context.Context, ListOptions) ([]Game, error) {
	return append([]Game(nil), p.games...), nil
}
func (p *testProvider) Game(_ context.Context, id string) (Game, error) {
	for _, g := range p.games {
		if g.ID == id {
			return g, nil
		}
	}
	return Game{}, ErrNotFound
}
func (p *testProvider) Status(context.Context) any { return nil }

type metaProvider struct{ testProvider }

func (p *metaProvider) Details(_ context.Context, id, lang string) (Details, error) {
	return Details{ShortDescription: "about " + id, Language: lang, ReleaseDate: "17 sept. 2020"}, nil
}
func (p *metaProvider) LaunchPlan(_ context.Context, id string, _ SunshineEnv) (LaunchPlan, error) {
	return LaunchPlan{Name: id, Command: []string{"run", id}}, nil
}

type fakeArtwork struct {
	mu       sync.Mutex
	cached   map[string]Artwork
	resolved []string
	queued   []string
}

func (f *fakeArtwork) Cached(g Game) (Artwork, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.cached[g.Provider+"/"+g.ID]
	return a, ok
}
func (f *fakeArtwork) Resolve(_ context.Context, g Game) (Artwork, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved = append(f.resolved, g.ID)
	return Artwork{Portrait: "sgdb://" + g.ID}, nil
}
func (f *fakeArtwork) Prefetch(gs []Game) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range gs {
		f.queued = append(f.queued, g.ID)
	}
}

type running map[string]bool

func (r running) Running(p, id string) bool { return r[p+"/"+id] }

func newTestRegistry(t *testing.T) (*Registry, *fakeArtwork) {
	steam := &testProvider{id: "steam", games: []Game{
		{Provider: "steam", ID: "620", Name: "portal 2", Artwork: Artwork{Portrait: "cdn://620", Hero: "cdn://620/hero"}},
		{Provider: "steam", ID: "570", Name: "Dota 2", Artwork: Artwork{Portrait: "cdn://570"}},
	}}
	emu := &metaProvider{testProvider{id: "emu", games: []Game{{Provider: "emu", ID: "smw", Name: "Super Mario World"}}}}
	r, err := NewRegistry(steam, emu)
	if err != nil {
		t.Fatal(err)
	}
	r.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	art := &fakeArtwork{cached: map[string]Artwork{"steam/620": {Portrait: "sgdb://620", Logo: "sgdb://620/logo"}}}
	r.Artwork = art
	r.Sessions = running{"emu/smw": true}
	return r, art
}

func TestRegistryValidatesIDs(t *testing.T) {
	if _, err := NewRegistry(&testProvider{id: "Steam"}); err == nil {
		t.Error("uppercase id accepted")
	}
	if _, err := NewRegistry(&testProvider{id: "a"}, &testProvider{id: "a"}); err == nil {
		t.Error("duplicate id accepted")
	}
}

func TestRegistryGames(t *testing.T) {
	r, art := newTestRegistry(t)
	games, err := r.Games(context.Background(), Filter{}, ListOptions{})
	if err != nil || len(games) != 3 {
		t.Fatalf("games: %v %v", games, err)
	}
	if games[0].ID != "570" || games[1].ID != "620" || games[2].ID != "smw" {
		t.Errorf("order: %v %v %v", games[0].Name, games[1].Name, games[2].Name)
	}
	// SteamGridDB first, Steam CDN fills the gaps.
	if a := games[1].Artwork; a.Portrait != "sgdb://620" || a.Hero != "cdn://620/hero" || a.Logo != "sgdb://620/logo" {
		t.Errorf("merged artwork %+v", a)
	}
	if !games[2].Running || games[0].Running {
		t.Error("running flags")
	}
	if len(art.queued) != 2 {
		t.Errorf("prefetch %v", art.queued)
	}
	r.ArtworkPrefer = PreferProvider
	games, _ = r.Games(context.Background(), Filter{Provider: "steam"}, ListOptions{})
	if len(games) != 2 || games[1].Artwork.Portrait != "cdn://620" || games[1].Artwork.Logo != "sgdb://620/logo" {
		t.Errorf("provider preference: %+v", games)
	}
}

func TestRegistryGameDetails(t *testing.T) {
	r, art := newTestRegistry(t)
	g, err := r.Game(context.Background(), "emu", "smw", GameOptions{Details: true, Language: "fr"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Details == nil || g.Details.ShortDescription != "about smw" || g.Details.Language != "fr" {
		t.Errorf("details %+v", g.Details)
	}
	if g.Details.ReleaseDateISO != "2020-09-17" || g.Details.ReleaseYear != 2020 {
		t.Errorf("release date not parsed: %+v", g.Details)
	}
	if g.Artwork.Portrait != "sgdb://smw" || len(art.resolved) != 1 {
		t.Errorf("artwork not resolved: %+v", g.Artwork)
	}
	g, _ = r.Game(context.Background(), "steam", "570", GameOptions{Details: true})
	if g.Details != nil {
		t.Error("details for a provider without metadata")
	}
	if _, err := r.Game(context.Background(), "gog", "1", GameOptions{}); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("unknown provider: %v", err)
	}
}

func TestRegistryCapabilities(t *testing.T) {
	r, _ := newTestRegistry(t)
	infos := r.Infos()
	if infos[0].Capabilities.Launch || !infos[0].Capabilities.Artwork {
		t.Errorf("steam caps %+v", infos[0].Capabilities)
	}
	if c := infos[1].Capabilities; !c.Launch || !c.Stop || !c.Metadata || c.Install {
		t.Errorf("emu caps %+v", c)
	}
	if _, err := r.Installer("emu"); !errors.Is(err, ErrNotSupported) {
		t.Errorf("installer: %v", err)
	}
	if _, err := r.Plan(context.Background(), "steam", "570", SunshineEnv{}); !errors.Is(err, ErrNotSupported) {
		t.Errorf("plan without launcher: %v", err)
	}
	p, err := r.Plan(context.Background(), "emu", "smw", SunshineEnv{})
	if err != nil || p.Provider != "emu" || p.GameID != "smw" || p.Watch.Kind != WatchProcess {
		t.Errorf("plan %+v %v", p, err)
	}
}

func TestIsLocalArtwork(t *testing.T) {
	for v, want := range map[string]bool{
		"/home/me/cover.png": true, `C:\covers\a.png`: true, "d:/a.png": true, `\\nas\covers\a.png`: true,
		"": false, "https://x/a.png": false, "cdn://620": false, "/v1/games/custom/a/artwork/logo": false,
		"//cdn.example/a.png": false, "data:image/png;base64,xx": false, "relative.png": false,
	} {
		if got := IsLocalArtwork(v); got != want {
			t.Errorf("IsLocalArtwork(%q) = %v", v, got)
		}
	}
}

type partialProvider struct{ metaProvider }

func (p *partialProvider) PartialMetadata() bool { return true }
func (p *partialProvider) Details(_ context.Context, id, lang string) (Details, error) {
	return Details{Developers: []string{"typed by the user"}, Source: "custom", Language: lang}, nil
}

type fakeEnricher struct {
	known  map[string]Enrichment
	queued []string
}

func (f *fakeEnricher) Cached(g Game, _ string) (Enrichment, bool) {
	e, ok := f.known[g.ID]
	return e, ok
}
func (f *fakeEnricher) Resolve(_ context.Context, g Game, _ string) (Enrichment, error) {
	return f.known[g.ID], nil
}
func (f *fakeEnricher) Prefetch(gs []Game, _ string) {
	for _, g := range gs {
		f.queued = append(f.queued, g.ID)
	}
}

func TestRegistryEnrichment(t *testing.T) {
	steam := &metaProvider{testProvider{id: "steam", games: []Game{{Provider: "steam", ID: "620", Name: "Portal 2"}}}}
	custom := &partialProvider{metaProvider{testProvider{id: "custom", games: []Game{
		{Provider: "custom", ID: "dread", Name: "Metroid Dread", Categories: []string{"Switch"}},
		{Provider: "custom", ID: "new", Name: "New game"},
	}}}}
	r, _ := NewRegistry(steam, custom)
	enr := &fakeEnricher{known: map[string]Enrichment{
		"dread": {Details: Details{Description: "Samus", Developers: []string{"MercurySteam"}, Source: "igdb"},
			Categories: []string{"Action"}, Tags: []string{"Solo"}, Artwork: Artwork{Portrait: "igdb://cover"}},
		"620": {Categories: []string{"never used"}},
	}}
	r.Metadata = enr
	art := &fakeArtwork{cached: map[string]Artwork{"custom/dread": {Hero: "sgdb://hero"}}}
	r.Artwork = art
	games, _ := r.Games(context.Background(), Filter{Categories: []string{"Action"}}, ListOptions{})
	if len(games) != 1 || games[0].ID != "dread" || strings.Join(games[0].Categories, ",") != "Switch,Action" ||
		games[0].Artwork.Portrait != "igdb://cover" || games[0].Artwork.Hero != "sgdb://hero" {
		t.Fatalf("enriched list %+v", games)
	}
	if len(enr.queued) != 1 || enr.queued[0] != "new" {
		t.Errorf("queued %v (Steam games are never enriched)", enr.queued)
	}
	g, _ := r.Game(context.Background(), "custom", "dread", GameOptions{Details: true})
	if d := g.Details; d == nil || d.Developers[0] != "typed by the user" || d.Description != "Samus" || d.Source != "custom+igdb" {
		t.Errorf("details %+v", g.Details)
	}
	if !r.Capabilities(custom).Metadata {
		t.Error("metadata capability")
	}
}

type fixedOverrides map[string]Override

func (f fixedOverrides) Override(p, id string) Override { return f[p+"/"+id] }

func TestRegistryOverrides(t *testing.T) {
	r, art := newTestRegistry(t)
	r.Overrides = fixedOverrides{"steam/620": {SteamGridDBID: 9, Artwork: Artwork{Hero: "https://chosen/hero"}}}
	games, err := r.Games(context.Background(), Filter{Provider: "steam"}, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := games[1]
	if g.SteamGridDBID != 9 || g.Artwork.Hero != "https://chosen/hero" || g.Artwork.Portrait != "sgdb://620" {
		t.Errorf("listed %+v", g)
	}
	one, err := r.Game(context.Background(), "steam", "620", GameOptions{})
	if err != nil || one.Artwork.Hero != "https://chosen/hero" {
		t.Errorf("game %+v %v", one.Artwork, err)
	}
	auto, _ := r.Game(context.Background(), "steam", "620", GameOptions{Automatic: true})
	if auto.Artwork.Hero != "cdn://620/hero" {
		t.Errorf("automatic %+v", auto.Artwork)
	}
	if err := r.Refresh(context.Background(), "steam", "620"); err != nil || len(art.resolved) == 0 || art.resolved[len(art.resolved)-1] != "620" {
		t.Errorf("refresh: %v %v", err, art.resolved)
	}
}

// TestRegistryPortraitClean: the cover without logo comes from the shared
// source only (never from the provider's or IGDB's covers, which have the
// logo), whatever the preference, and a local file or the user's choice wins.
func TestRegistryPortraitClean(t *testing.T) {
	steam := &testProvider{id: "steam", games: []Game{
		{Provider: "steam", ID: "620", Name: "Portal 2", Artwork: Artwork{Portrait: "cdn://620"}},
		{Provider: "steam", ID: "570", Name: "Dota 2", Artwork: Artwork{Portrait: "cdn://570"}},
	}}
	custom := &partialProvider{metaProvider{testProvider{id: "custom", games: []Game{
		{Provider: "custom", ID: "dread", Name: "Metroid Dread", Artwork: Artwork{PortraitClean: "/covers/dread.png"}},
		{Provider: "custom", ID: "smw", Name: "Super Mario World"},
	}}}}
	r, err := NewRegistry(steam, custom)
	if err != nil {
		t.Fatal(err)
	}
	r.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	r.Metadata = &fakeEnricher{known: map[string]Enrichment{"smw": {Artwork: Artwork{Portrait: "igdb://cover"}}}}
	r.Artwork = &fakeArtwork{cached: map[string]Artwork{
		"steam/620":    {Portrait: "sgdb://620", PortraitClean: "sgdb://620/clean"},
		"steam/570":    {Portrait: "sgdb://570"},
		"custom/dread": {PortraitClean: "sgdb://dread/clean"},
		"custom/smw":   {},
	}}
	r.Overrides = fixedOverrides{"steam/570": {Artwork: Artwork{PortraitClean: "https://chosen/clean"}}}
	for _, prefer := range []ArtworkPreference{PreferShared, PreferProvider} {
		r.ArtworkPrefer = prefer
		want := map[string]string{"620": "sgdb://620/clean", "570": "https://chosen/clean", "dread": "/covers/dread.png", "smw": ""}
		games, err := r.Games(context.Background(), Filter{}, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range games {
			if g.Artwork.PortraitClean != want[g.ID] {
				t.Errorf("%s: %s portrait_clean %q, want %q", prefer, g.ID, g.Artwork.PortraitClean, want[g.ID])
			}
		}
	}
	auto, _ := r.Game(context.Background(), "steam", "570", GameOptions{Automatic: true})
	if auto.Artwork.PortraitClean != "" || auto.Artwork.Portrait == "" {
		t.Errorf("automatic 570 %+v (no fallback from a cover with logo)", auto.Artwork)
	}
}
