package shortcuts

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func TestShortcutsList(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		lang, steam string
		want        []string
		desktop     string
	}{
		{"fr", "steam", []string{Desktop, BigPicture}, "Bureau"},
		{"en", "steam", []string{Desktop, BigPicture}, "Desktop"},
		{"de", "", []string{Desktop}, "Desktop"},
	} {
		p := New(Config{Language: tc.lang, SteamCmd: tc.steam})
		gs, err := p.Games(ctx, provider.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, g := range gs {
			ids = append(ids, g.ID)
			if g.Provider != ProviderID || g.Kind != provider.KindShortcut || !g.Installed || g.State != provider.StateInstalled {
				t.Errorf("%s: %+v", tc.lang, g)
			}
		}
		if !slices.Equal(ids, tc.want) {
			t.Errorf("%s/%q: ids %v", tc.lang, tc.steam, ids)
		}
		if gs[0].Name != tc.desktop {
			t.Errorf("%s: desktop name %q", tc.lang, gs[0].Name)
		}
		if tc.steam != "" && gs[1].Name != "Steam Big Picture" {
			t.Errorf("big picture name %q", gs[1].Name)
		}
	}
	p := New(Config{})
	if _, err := p.Game(ctx, BigPicture); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("big picture without steam: %v", err)
	}
	if _, err := p.LaunchPlan(ctx, "nope", provider.SunshineEnv{}); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("unknown shortcut: %v", err)
	}
}

func TestShortcutsCapabilities(t *testing.T) {
	p := New(Config{SteamCmd: "steam"})
	r, err := provider.NewRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	if c := r.Capabilities(p); c != (provider.Capabilities{Launch: true, Stop: true}) {
		t.Errorf("capabilities %+v", c)
	}
}

func TestShortcutsLaunchPlans(t *testing.T) {
	ctx := context.Background()
	p := New(Config{SteamCmd: `C:\Program Files (x86)\Steam\steam.exe`})
	plan, err := p.LaunchPlan(ctx, Desktop, provider.SunshineEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Watch.Kind != provider.WatchHold || len(plan.Command) != 0 || len(plan.StopCommand) != 0 || plan.Watch.CloseURI != "" ||
		!plan.Ready.Immediate || len(plan.Ready.Probes) != 0 {
		t.Errorf("desktop plan %+v", plan)
	}
	plan, err = p.LaunchPlan(ctx, BigPicture, provider.SunshineEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Watch.Kind != provider.WatchHold || !plan.Detach || plan.Name != "Steam Big Picture" ||
		!slices.Equal(plan.Command, []string{`C:\Program Files (x86)\Steam\steam.exe`, "steam://open/bigpicture"}) ||
		!slices.Equal(plan.StopCommand, []string{`C:\Program Files (x86)\Steam\steam.exe`, "steam://close/bigpicture"}) ||
		plan.Watch.CloseURI != "steam://close/bigpicture" ||
		plan.Ready.Immediate || len(plan.Ready.Probes) != 1 || plan.Ready.Probes[0].Type != "fullscreen" ||
		plan.Ready.Probes[0].Owner != "any" || plan.Ready.Probes[0].Title != "(?i)^Steam Big Picture Mode$" || plan.Ready.Validate() != nil {
		t.Errorf("big picture plan %+v", plan)
	}
}
