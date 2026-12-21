package steam

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// layout creates files (and their folders) under dir; a name ending in "/"
// is an empty folder, "name=content" a file with that content.
func layout(t *testing.T, dir string, names ...string) string {
	t.Helper()
	for _, n := range names {
		n, content, _ := strings.Cut(n, "=")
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
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDetectEngine(t *testing.T) {
	// A Godot pack starts with GDPC; an executable with an embedded pack ends
	// with it (after the pack size).
	const pck, embedded = "=GDPC\x02\x00\x00\x00", "=\x7fELF....\x10\x00\x00\x00\x00\x00\x00\x00GDPC"
	for _, tc := range []struct {
		name  string
		files []string
		exec  string // file made executable
		want  Engine
	}{
		// Hollow Knight Silksong, native Linux build on Mewenn.
		{"unity linux player", []string{"Hollow Knight Silksong", "UnityPlayer.so", "Hollow Knight Silksong_Data/globalgamemanagers"}, "", EngineUnity},
		// Windows build run through Proton.
		{"unity windows player", []string{"Game.exe", "UnityPlayer.dll", "Game_Data/globalgamemanagers"}, "", EngineUnity},
		// Unity < 2017.2: player linked into the executable.
		{"old unity linux player", []string{"Game.x86_64", "Game_Data/mainData"}, "", EngineUnity},
		{"unity webgl-style data", []string{"Game.exe", "Game_Data/data.unity3d"}, "", EngineUnity},
		{"unity player one folder down", []string{"launcher.sh", "bin/UnityPlayer.so"}, "", EngineUnity},
		{"unity data one folder down", []string{"Windows/Game.exe", "Windows/Game_Data/globalgamemanagers"}, "", EngineUnity},
		{"unity two folders down", []string{"a/b/UnityPlayer.so"}, "", ""},
		{"other _Data folder", []string{"Game.exe", "Save_Data/slot1.sav"}, "", ""},

		// Unreal Engine 4 and 5 (A Walk in the Woods, Windows build).
		{"unreal 4", []string{
			"AWalkInTheWoods.exe", "Engine/Binaries/ThirdParty/PhysX3/Win64/PhysX3_x64.dll",
			"AWalkInTheWoods/Binaries/Win64/AWalkInTheWoods-Win64-Shipping.exe",
			"AWalkInTheWoods/Content/Paks/AWalkInTheWoods-WindowsNoEditor.pak",
		}, "", EngineUnreal},
		{"unreal paks only", []string{"Game/Content/Paks/pakchunk0-Windows.pak"}, "", EngineUnreal},
		{"unreal shipping executable only", []string{"Game/Binaries/Linux/Game-Linux-Shipping"}, "", EngineUnreal},
		{"unreal one folder down", []string{"WindowsNoEditor/Game/Content/Paks/Game-WindowsNoEditor.pak"}, "", EngineUnreal},
		// Unreal Engine 3 (BioShock Infinite).
		{"unreal 3", []string{"Binaries/Win32/BioShockInfinite.exe", "XGame/CookedPCConsole_FR/Startup_FR.xxx", "Engine/Config/BaseEngine.ini"}, "", EngineUnreal},
		{"Content/Paks without pak", []string{"Game.exe", "Game/Content/Paks/"}, "", ""},
		{"CookedPC without Binaries", []string{"Game.exe", "Game/CookedPC/x.upk"}, "", ""},

		// Source (Team Fortress 2) and Source 2 (Half-Life: Alyx, Dota 2).
		{"source", []string{"hl2.sh", "tf_linux64", "tf/gameinfo.txt", "tf/tf2_misc_dir.vpk"}, "", EngineSource},
		{"source 2", []string{"game/bin/win64/hlvr.exe", "game/hlvr/gameinfo.gi", "game/hlvr/pak01_dir.vpk"}, "", EngineSource},
		{"source 2 linux", []string{"game/bin/linuxsteamrt64/dota2", "game/dota/gameinfo.gi"}, "", EngineSource},
		{"source 2 without gameinfo", []string{"game/bin/linuxsteamrt64/dota2", "game/dota/pak01_dir.vpk"}, "", ""},
		{"gameinfo.txt two folders down", []string{"a/b/gameinfo.txt"}, "", ""},

		// Godot 3 and 4: pack next to the executable, or embedded in it.
		{"godot pck", []string{"Game.x86_64", "Game.pck" + pck}, "", EngineGodot},
		{"godot pck one folder down", []string{"linux/Game.x86_64", "linux/Game.pck" + pck}, "", EngineGodot},
		{"godot embedded exe", []string{"Game.exe" + embedded}, "", EngineGodot},
		{"godot embedded linux", []string{"Game" + embedded}, "Game", EngineGodot},
		// Wwise sound banks are .pck files too.
		{"wwise pck", []string{"Game.exe", "Audio/Init.pck=AKPK\x00\x00"}, "", ""},
		{"empty pck", []string{"Game.x86_64", "Game.pck"}, "", ""},
		// Only executables are read for an embedded pack.
		{"data file ending like a pack", []string{"Game.exe", "data.bin" + embedded}, "", ""},
		{"no execute bit", []string{"Game" + embedded}, "", ""},

		{"empty", nil, "", ""},
	} {
		dir := layout(t, t.TempDir(), tc.files...)
		if tc.exec != "" {
			if err := os.Chmod(filepath.Join(dir, tc.exec), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if got := DetectEngine(dir); got != tc.want {
			t.Errorf("%s: DetectEngine = %q, want %q", tc.name, got, tc.want)
		}
	}
	if DetectEngine("") != "" || DetectEngine(filepath.Join(t.TempDir(), "missing")) != "" {
		t.Error("no folder, no engine")
	}
}

func TestResolutionArgs(t *testing.T) {
	env := provider.SunshineEnv{Width: 2532, Height: 1170, FPS: 60}
	for _, tc := range []struct {
		engine Engine
		want   []string
		// user's arguments that already set the size
		user [][]string
	}{
		{EngineUnity, []string{"-screen-width", "2532", "-screen-height", "1170"}, [][]string{{"-screen-height", "1080"}, {"-screen-width", "1920"}}},
		{EngineUnreal, []string{"-ResX=2532", "-ResY=1170"}, [][]string{{"-ResX=1920"}, {"-resy=1080"}, {"ResX=1920"}}},
		{EngineSource, []string{"-w", "2532", "-h", "1170"}, [][]string{{"-w", "1920"}, {"-h", "1080"}, {"-width", "1920"}, {"-height", "1080"}}},
		{EngineGodot, []string{"--resolution", "2532x1170"}, [][]string{{"--resolution", "1920x1080"}}},
	} {
		if got := resolutionArgs(tc.engine, env, []string{"-novid"}); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: args %q, want %q", tc.engine, got, tc.want)
		}
		// No stream resolution (launch outside Sunshine), or one half missing.
		for _, env := range []provider.SunshineEnv{{}, {Width: 2560}, {Height: 1440}} {
			if got := resolutionArgs(tc.engine, env, nil); got != nil {
				t.Errorf("%s %+v: args %q", tc.engine, env, got)
			}
		}
		// --steam-launch-args already sets the size: it wins.
		for _, user := range tc.user {
			if got := resolutionArgs(tc.engine, env, user); got != nil {
				t.Errorf("%s: args %q over the user's %q", tc.engine, got, user)
			}
		}
	}
	if got := resolutionArgs("", env, nil); got != nil {
		t.Errorf("unknown engine: args %q", got)
	}
}

func TestParseEngines(t *testing.T) {
	for in, want := range map[string][]Engine{
		"all":                   Engines,
		"none":                  {},
		"":                      {},
		"source":                {EngineSource},
		" Godot , unreal,godot": {EngineGodot, EngineUnreal},
	} {
		got, err := ParseEngines(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"unity,cryengine", "all,unity", "unity,"} {
		if _, err := ParseEngines(in); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

// A game of an engine in ResolutionEngines gets the stream resolution
// through -applaunch; other games, and engines left out, keep
// steam://rungameid.
func TestLaunchPlanEngines(t *testing.T) {
	s, _, in := newTestProvider(t, false)
	s.cfg.ClientCmd = "steam"
	dir := filepath.Join(in.Root, "steamapps", "common", "dota 2 beta")
	ctx := context.Background()
	env := provider.SunshineEnv{Width: 2560, Height: 1440, FPS: 120}
	command := func(env provider.SunshineEnv) []string {
		t.Helper()
		plan, err := s.LaunchPlan(ctx, "570", env)
		if err != nil {
			t.Fatal(err)
		}
		return plan.Command
	}
	rungameid := []string{"steam", "steam://rungameid/570"}

	s.cfg.ResolutionEngines = Engines
	layout(t, dir, "game/bin/linuxsteamrt64/dota2")
	if got := command(env); !reflect.DeepEqual(got, rungameid) {
		t.Errorf("unknown engine: command %q", got)
	}

	layout(t, dir, "game/dota/gameinfo.gi")
	if got, want := command(env), []string{"steam", "-applaunch", "570", "-w", "2560", "-h", "1440"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Source 2: command %q", got)
	}

	s.cfg.LaunchArgs = "-novid -refresh {fps}"
	if got, want := command(env), []string{"steam", "-applaunch", "570", "-novid", "-refresh", "120", "-w", "2560", "-h", "1440"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Source 2 with launch args: command %q", got)
	}
	s.cfg.LaunchArgs = "-w {width} -h 1000"
	if got, want := command(env), []string{"steam", "-applaunch", "570", "-w", "2560", "-h", "1000"}; !reflect.DeepEqual(got, want) {
		t.Errorf("launch args setting the size: command %q", got)
	}

	s.cfg.LaunchArgs = ""
	if got := command(provider.SunshineEnv{}); !reflect.DeepEqual(got, rungameid) {
		t.Errorf("without a stream: command %q", got)
	}

	// Unity is detected first, and can be left out on its own.
	layout(t, dir, "UnityPlayer.so", "dota_Data/globalgamemanagers")
	if got, want := command(env), []string{"steam", "-applaunch", "570", "-screen-width", "2560", "-screen-height", "1440"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Unity: command %q", got)
	}
	s.cfg.ResolutionEngines = []Engine{EngineUnreal, EngineSource, EngineGodot}
	if got := command(env); !reflect.DeepEqual(got, rungameid) {
		t.Errorf("Unity left out: command %q", got)
	}

	s.cfg.ResolutionEngines = nil
	if got := command(env); !reflect.DeepEqual(got, rungameid) {
		t.Errorf("no engine: command %q", got)
	}
}

// With Config.Gamescope, a launch during a stream gets the expanded command
// as its wrapper; without a stream, or without the option, none.
func TestLaunchPlanGamescope(t *testing.T) {
	s, _, _ := newTestProvider(t, false)
	ctx := context.Background()
	env := provider.SunshineEnv{Width: 2532, Height: 1170, FPS: 60}
	plan, err := s.LaunchPlan(ctx, "570", env)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Wrapper != nil {
		t.Errorf("option off: wrapper %q", plan.Wrapper)
	}
	s.cfg.Gamescope = "gamescope -W {width} -H {height} -r {fps} -f"
	plan, _ = s.LaunchPlan(ctx, "570", env)
	if want := []string{"gamescope", "-W", "2532", "-H", "1170", "-r", "60", "-f"}; !reflect.DeepEqual(plan.Wrapper, want) {
		t.Errorf("wrapper %q, want %q", plan.Wrapper, want)
	}
	if len(plan.Command) != 2 || plan.Command[1] != "steam://rungameid/570" {
		t.Errorf("command %q: the wrapper does not change it", plan.Command)
	}
	plan, _ = s.LaunchPlan(ctx, "570", provider.SunshineEnv{})
	if plan.Wrapper != nil {
		t.Errorf("without a stream: wrapper %q", plan.Wrapper)
	}
}
