package provider

import (
	"context"
	"testing"
	"time"
)

// shortcutProvider stands in for the built-in system provider.
type shortcutProvider struct{ testProvider }

func (p *shortcutProvider) Plain() bool { return true }
func (p *shortcutProvider) LaunchPlan(_ context.Context, id string, _ SunshineEnv) (LaunchPlan, error) {
	return LaunchPlan{Name: id, Watch: Watch{Kind: WatchHold}}, nil
}

type history map[string]Activity

func (h history) Activity(p, id string) (Activity, bool) {
	a, ok := h[p+"/"+id]
	return a, ok
}

func newKindRegistry(t *testing.T) (*Registry, *fakeArtwork, *fakeEnricher) {
	t.Helper()
	r, art := newTestRegistry(t)
	sys := &shortcutProvider{testProvider{id: "system", games: []Game{
		{Provider: "system", ID: "desktop", Name: "Desktop", Kind: KindShortcut, Installed: true},
	}}}
	if err := r.Add(sys); err != nil {
		t.Fatal(err)
	}
	played := time.Date(2026, 11, 1, 20, 0, 0, 0, time.UTC)
	r.History = history{
		"system/desktop": {LastPlayed: played, TotalSeconds: 7200, Sessions: 3},
		"emu/smw":        {LastPlayed: played, TotalSeconds: 600, Sessions: 1},
	}
	enr := &fakeEnricher{}
	r.Metadata = enr
	return r, art, enr
}

func TestRegistryKindFilter(t *testing.T) {
	r, _, _ := newKindRegistry(t)
	ctx := context.Background()
	ids := func(f Filter) []string {
		t.Helper()
		gs, err := r.Games(ctx, f, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, g := range gs {
			out = append(out, g.Provider+"/"+g.ID+":"+g.Kind)
		}
		return out
	}
	if got := ids(Filter{}); len(got) != 3 || got[0] != "steam/570:game" {
		t.Errorf("default (games only): %v", got)
	}
	if got := ids(Filter{Kind: KindGame}); len(got) != 3 {
		t.Errorf("kind=game: %v", got)
	}
	if got := ids(Filter{Kind: KindShortcut}); len(got) != 1 || got[0] != "system/desktop:shortcut" {
		t.Errorf("kind=shortcut: %v", got)
	}
	if got := ids(Filter{Kind: KindAll}); len(got) != 4 {
		t.Errorf("kind=all: %v", got)
	}
	if got := ids(Filter{Provider: "system"}); len(got) != 0 {
		t.Errorf("provider=system without kind: %v", got)
	}
	for _, k := range []string{"", "game", "shortcut", "all"} {
		if !ValidKind(k) {
			t.Errorf("%q refused", k)
		}
	}
	if ValidKind("games") {
		t.Error("games accepted")
	}
}

// Shortcuts get no shared artwork or metadata, and stay out of the play
// statistics, while games keep theirs.
func TestRegistryShortcutsArePlain(t *testing.T) {
	r, art, enr := newKindRegistry(t)
	ctx := context.Background()
	gs, err := r.Games(ctx, Filter{Kind: KindAll}, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var desk, smw Game
	for _, g := range gs {
		switch g.ID {
		case "desktop":
			desk = g
		case "smw":
			smw = g
		}
	}
	if desk.LastPlayed != nil || desk.PlaytimeMinutes != 0 || desk.Activity != nil || desk.Played() {
		t.Errorf("shortcut has play statistics: %+v", desk)
	}
	if smw.PlaytimeMinutes != 10 || smw.LastPlayed == nil {
		t.Errorf("game lost its play statistics: %+v", smw)
	}
	for _, id := range art.queued {
		if id == "desktop" {
			t.Error("shortcut queued for shared artwork")
		}
	}
	for _, g := range enr.queued {
		if g == "desktop" {
			t.Error("shortcut queued for metadata")
		}
	}
	SortGames(gs, SortPlaytime)
	if gs[0].ID != "smw" {
		t.Errorf("sort=playtime first: %s", gs[0].ID)
	}

	g, err := r.Game(ctx, "system", "desktop", GameOptions{Details: true})
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != KindShortcut || !g.Artwork.Empty() || g.Details != nil || g.Activity != nil {
		t.Errorf("shortcut game %+v", g)
	}
	for _, id := range art.resolved {
		if id == "desktop" {
			t.Error("shortcut artwork resolved")
		}
	}
	if g, _ := r.Game(ctx, "steam", "570", GameOptions{}); g.Kind != KindGame {
		t.Errorf("game kind %q", g.Kind)
	}

	p, _ := r.Get("system")
	if c := r.Capabilities(p); c != (Capabilities{Launch: true, Stop: true}) {
		t.Errorf("system capabilities %+v", c)
	}
	plan, err := r.Plan(ctx, "system", "desktop", SunshineEnv{})
	if err != nil || plan.Watch.Kind != WatchHold || plan.Provider != "system" || plan.GameID != "desktop" {
		t.Errorf("plan %+v %v", plan, err)
	}
}
