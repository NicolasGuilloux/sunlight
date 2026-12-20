package steam

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// layout creates files (and their folders) under a new temporary dir; a
// name ending in "/" is an empty folder.
func layout(t *testing.T, dir string, names ...string) string {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if n[len(n)-1] == '/' {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestIsUnityGame(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		want  bool
	}{
		// Hollow Knight Silksong, native Linux build on Mewenn.
		{"linux player", []string{"Hollow Knight Silksong", "UnityPlayer.so", "Hollow Knight Silksong_Data/globalgamemanagers"}, true},
		// Windows build run through Proton.
		{"windows player", []string{"Game.exe", "UnityPlayer.dll", "Game_Data/globalgamemanagers"}, true},
		// Unity < 2017.2: player linked into the executable.
		{"old linux player", []string{"Game.x86_64", "Game_Data/mainData"}, true},
		{"webgl-style data", []string{"Game.exe", "Game_Data/data.unity3d"}, true},
		{"player one folder down", []string{"launcher.sh", "bin/UnityPlayer.so"}, true},
		{"data one folder down", []string{"Windows/Game.exe", "Windows/Game_Data/globalgamemanagers"}, true},
		// Not Unity: a "_Data" folder without Unity's files, Source 2, Godot.
		{"other _Data folder", []string{"Game.exe", "Save_Data/slot1.sav"}, false},
		{"source 2", []string{"game/bin/linuxsteamrt64/hlvr", "game/hlvr/pak01_dir.vpk"}, false},
		{"godot", []string{"Game.x86_64", "Game.pck"}, false},
		{"unity two folders down", []string{"a/b/UnityPlayer.so"}, false},
		{"empty", nil, false},
	} {
		dir := layout(t, t.TempDir(), tc.files...)
		if got := IsUnityGame(dir); got != tc.want {
			t.Errorf("%s: IsUnityGame = %v, want %v", tc.name, got, tc.want)
		}
	}
	if IsUnityGame("") || IsUnityGame(filepath.Join(t.TempDir(), "missing")) {
		t.Error("no folder is not a Unity game")
	}
}

func TestUnityScreenArgs(t *testing.T) {
	want := []string{"-screen-width", "2532", "-screen-height", "1170", "-screen-fullscreen", "1"}
	if got := unityScreenArgs(provider.SunshineEnv{Width: 2532, Height: 1170, FPS: 60}, []string{"-novid"}); !reflect.DeepEqual(got, want) {
		t.Errorf("args %q, want %q", got, want)
	}
	// No stream resolution (launch outside Sunshine), or one half missing.
	for _, env := range []provider.SunshineEnv{{}, {Width: 2560}, {Height: 1440}} {
		if got := unityScreenArgs(env, nil); got != nil {
			t.Errorf("%+v: args %q", env, got)
		}
	}
	// --steam-launch-args already sets the screen size: it wins.
	if got := unityScreenArgs(provider.SunshineEnv{Width: 2560, Height: 1440}, []string{"-screen-height", "1080"}); got != nil {
		t.Errorf("args %q over the user's", got)
	}
}

// A Unity game gets the stream resolution through -applaunch; other games,
// and Unity games with the option off, keep steam://rungameid.
func TestLaunchPlanUnity(t *testing.T) {
	s, _, in := newTestProvider(t, false)
	s.cfg.ClientCmd = "steam"
	dir := filepath.Join(in.Root, "steamapps", "common", "dota 2 beta")
	ctx := context.Background()
	env := provider.SunshineEnv{Width: 2560, Height: 1440, FPS: 120}

	s.cfg.UnityResolution = true
	layout(t, dir, "game/bin/linuxsteamrt64/dota2")
	plan, err := s.LaunchPlan(ctx, "570", env)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"steam", "steam://rungameid/570"}; !reflect.DeepEqual(plan.Command, want) {
		t.Errorf("not Unity: command %q", plan.Command)
	}

	layout(t, dir, "UnityPlayer.so", "dota_Data/globalgamemanagers")
	plan, _ = s.LaunchPlan(ctx, "570", env)
	if want := []string{"steam", "-applaunch", "570", "-screen-width", "2560", "-screen-height", "1440", "-screen-fullscreen", "1"}; !reflect.DeepEqual(plan.Command, want) {
		t.Errorf("Unity: command %q", plan.Command)
	}

	s.cfg.LaunchArgs = "-novid -refresh {fps}"
	plan, _ = s.LaunchPlan(ctx, "570", env)
	if want := []string{"steam", "-applaunch", "570", "-novid", "-refresh", "120", "-screen-width", "2560", "-screen-height", "1440", "-screen-fullscreen", "1"}; !reflect.DeepEqual(plan.Command, want) {
		t.Errorf("Unity with launch args: command %q", plan.Command)
	}

	s.cfg.LaunchArgs = ""
	plan, _ = s.LaunchPlan(ctx, "570", provider.SunshineEnv{})
	if want := []string{"steam", "steam://rungameid/570"}; !reflect.DeepEqual(plan.Command, want) {
		t.Errorf("Unity without a stream: command %q", plan.Command)
	}

	s.cfg.UnityResolution = false
	plan, _ = s.LaunchPlan(ctx, "570", env)
	if want := []string{"steam", "steam://rungameid/570"}; !reflect.DeepEqual(plan.Command, want) {
		t.Errorf("option off: command %q", plan.Command)
	}
}
