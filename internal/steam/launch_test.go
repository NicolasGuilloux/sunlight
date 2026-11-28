package steam

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func TestLaunchPlan(t *testing.T) {
	s, _, in := newTestProvider(t, false)
	s.cfg.ClientCmd = "steam"
	plan, err := s.LaunchPlan(context.Background(), "570", provider.SunshineEnv{Width: 1920, Height: 1080})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"steam", "steam://rungameid/570"}; !reflect.DeepEqual(plan.Command, want) {
		t.Errorf("command %q", plan.Command)
	}
	w := plan.Watch
	if plan.Name != "Dota 2" || !plan.Detach || w.Kind != provider.WatchSteam || w.SteamAppID != 570 || w.StartTimeout != 180 {
		t.Errorf("plan %+v", plan)
	}
	if want := filepath.Join(in.Root, "steamapps", "common", "dota 2 beta"); w.InstallDir != want {
		t.Errorf("install dir %q, want %q", w.InstallDir, want)
	}

	// Launch arguments switch to -applaunch and take the stream parameters.
	s.cfg.LaunchArgs = "-fullscreen -w {width} -h {height} -refresh {fps}"
	plan, _ = s.LaunchPlan(context.Background(), "570", provider.SunshineEnv{Width: 2560, Height: 1440})
	if want := []string{"steam", "-applaunch", "570", "-fullscreen", "-w", "2560", "-h", "1440"}; !reflect.DeepEqual(plan.Command, want) {
		t.Errorf("command with args %q", plan.Command)
	}

	for id, want := range map[string]error{
		"1145360": provider.ErrNotInstalled, // downloading, no fully installed flag
		"620":     provider.ErrNotInstalled, // owned only
		"abc":     provider.ErrInvalidID,
	} {
		if _, err := s.LaunchPlan(context.Background(), id, provider.SunshineEnv{}); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", id, err, want)
		}
	}
}

func TestSteamIsALauncherAndMetadataSource(t *testing.T) {
	s, _, _ := newTestProvider(t, false)
	c := provider.CapabilitiesOf(s)
	if !c.Launch || !c.Stop || !c.Install || !c.Metadata {
		t.Errorf("capabilities %+v", c)
	}
	if s.ID() != "steam" || s.Name() != "Steam" {
		t.Errorf("identity %s %s", s.ID(), s.Name())
	}
}
