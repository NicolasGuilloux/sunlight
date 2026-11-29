package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/shortcuts"
	"github.com/NicolasGuilloux/sunlight/internal/steam"
	"github.com/NicolasGuilloux/sunlight/internal/steam/steamtest"
)

type nopLauncher struct{}

func (nopLauncher) Open(context.Context, string) error { return nil }
func (nopLauncher) Name() string                       { return "nop" }

func shortcutIDs(t *testing.T, p *shortcuts.Provider) []string {
	t.Helper()
	gs, err := p.Games(context.Background(), provider.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, g := range gs {
		ids = append(ids, g.ID)
	}
	return ids
}

func TestDetectSteam(t *testing.T) {
	in := steamtest.New(t, nil, nil)
	want, _ := filepath.EvalSymlinks(in.Root)

	// Disabled: no Steam, even with a valid root.
	if got, err := detectSteam(false, in.Root); got != "" || err != nil {
		t.Errorf("disabled: got %q, %v", got, err)
	}
	// Explicit root found.
	if got, err := detectSteam(true, in.Root); got != want || err != nil {
		t.Errorf("explicit root: got %q, %v, want %q", got, err, want)
	}
	// An explicit root that is not a Steam root stays an error.
	if _, err := detectSteam(true, t.TempDir()); !errors.Is(err, steam.ErrSteamNotFound) {
		t.Errorf("bad explicit root: err %v", err)
	}
}

func TestDetectSteamAuto(t *testing.T) {
	// Auto-detection that finds nothing runs without Steam, with no error.
	// HOME points to an empty folder: the per-user candidates are absent.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if _, err := steam.FindRoot(""); err == nil {
		t.Skip("a system-wide Steam installation exists on this machine")
	}
	got, err := detectSteam(true, "")
	if got != "" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	// Once Steam appears in a usual place, it is found.
	var root string
	switch runtime.GOOS {
	case "linux":
		root = filepath.Join(home, ".local", "share", "Steam")
	case "darwin":
		root = filepath.Join(home, "Library", "Application Support", "Steam")
	default:
		return // Windows looks in Program Files and the registry
	}
	if err := os.MkdirAll(filepath.Join(root, "steamapps"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := detectSteam(true, ""); got == "" || err != nil {
		t.Errorf("after install: got %q, %v", got, err)
	}
}

func TestShortcutsFollowSteam(t *testing.T) {
	// Without the Steam provider: the desktop only.
	if got := shortcutIDs(t, newShortcuts("fr", nil)); !reflect.DeepEqual(got, []string{shortcuts.Desktop}) {
		t.Errorf("without Steam: %v", got)
	}
	// With it: Big Picture, launched with the Steam client command.
	in := steamtest.New(t, nil, nil)
	st, err := steam.New(steam.Config{Root: in.Root, Launcher: nopLauncher{}, ClientCmd: "/opt/steam"})
	if err != nil {
		t.Fatal(err)
	}
	sys := newShortcuts("fr", st)
	if got := shortcutIDs(t, sys); !reflect.DeepEqual(got, []string{shortcuts.Desktop, shortcuts.BigPicture}) {
		t.Errorf("with Steam: %v", got)
	}
	plan, err := sys.LaunchPlan(context.Background(), shortcuts.BigPicture, provider.SunshineEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Command) == 0 || plan.Command[0] != "/opt/steam" {
		t.Errorf("plan command %v", plan.Command)
	}
}

func TestOpenURIWithoutSteam(t *testing.T) {
	if err := openURI(nil)(context.Background(), steam.CloseBigPictureURI); err == nil {
		t.Error("no error without a launcher")
	}
	if err := openURI(nopLauncher{})(context.Background(), steam.CloseBigPictureURI); err != nil {
		t.Error(err)
	}
}
