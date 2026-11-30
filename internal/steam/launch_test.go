package steam

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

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

// The launch check (Watch.AckLog) is asked from a running client, with
// more time for one that just started.
func TestLaunchPlanAck(t *testing.T) {
	s, _, _ := newTestProvider(t, false)
	orig := clientSince
	t.Cleanup(func() { clientSince = orig })
	for _, tc := range []struct {
		name    string
		since   time.Time
		ack     time.Duration
		want    bool
		timeout provider.Seconds
	}{
		{"no client", time.Time{}, defaultAckTimeout, false, 0},
		// Spacewar on Mewenn: launched 60 s after the install's restart.
		{"client starting", time.Now().Add(-60 * time.Second), defaultAckTimeout, true, 90},
		{"client settled", time.Now().Add(-time.Hour), defaultAckTimeout, true, 25},
		{"disabled", time.Now().Add(-time.Hour), -1, false, 0},
	} {
		clientSince = func(string) time.Time { return tc.since }
		s.cfg.AckTimeout = tc.ack
		plan, err := s.LaunchPlan(context.Background(), "570", provider.SunshineEnv{})
		if err != nil {
			t.Fatal(err)
		}
		w := plan.Watch
		if got := w.AckLog != ""; got != tc.want {
			t.Errorf("%s: ack %+v", tc.name, w)
			continue
		}
		if tc.want && (w.AckLog != filepath.Join(s.cfg.Root, "logs", "console_log.txt") ||
			w.ConnectionLog != filepath.Join(s.cfg.Root, "logs", "connection_log.txt") || w.AckTimeout != tc.timeout) {
			t.Errorf("%s: ack %+v", tc.name, w)
		}
		// The runner follows the login user's localconfig.vdf for an
		// accepted EULA.
		if tc.want && w.EulaConfig != filepath.Join(s.cfg.Root, "userdata", "22202", "config", "localconfig.vdf") {
			t.Errorf("%s: eula config %q", tc.name, w.EulaConfig)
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

// Installed games name their library: its libraryfolders.vdf label, else
// its path. Games not installed have no library.
func TestLibraryLabel(t *testing.T) {
	s, _, in := newTestProvider(t, false)
	games, err := s.Games(context.Background(), provider.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, g := range games {
		switch {
		case !g.Installed && g.Library == "":
			if g.LibraryLabel != "" {
				t.Errorf("%s: label %q without a library", g.ID, g.LibraryLabel)
			}
		case g.Library == in.Extra:
			seen["extra"] = true
			if g.LibraryLabel != "Games" {
				t.Errorf("%s: label %q, want Games", g.ID, g.LibraryLabel)
			}
		case g.Library == in.Root:
			seen["root"] = true
			if g.LibraryLabel != in.Root {
				t.Errorf("%s: label %q, want the path", g.ID, g.LibraryLabel)
			}
		}
	}
	if !seen["extra"] || !seen["root"] {
		t.Errorf("libraries seen %v", seen)
	}
}
