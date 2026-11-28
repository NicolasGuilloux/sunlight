package lichii

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/custom"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func write(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

const ini = `[UI]
Paths\gamedirs\size=4
Paths\gamedirs\1\path=SDMC
Paths\gamedirs\1\deep_scan=false
Paths\gamedirs\2\path=UserNAND
Paths\gamedirs\4\path=%s
Paths\gamedirs\4\deep_scan\default=true
Paths\gamedirs\4\deep_scan=true
`

func TestLichii(t *testing.T) {
	home := t.TempDir()
	roms := filepath.Join(home, "roms", "switch2")
	write(t, filepath.Join(home, ".config", "lichii", "qt-config.ini"), []byte(fmt.Sprintf(ini, roms)), 0o644)
	write(t, filepath.Join(roms, "Ocarina of Time [0400486024dec000][v131072].nup"), []byte("x"), 0o644)
	write(t, filepath.Join(roms, "Ocarina Update [0400486024dec800][v65536].nsp"), []byte("x"), 0o644)

	if _, ok := Detect(custom.Env{Home: home}); ok {
		t.Error("detected without an AppImage")
	}
	exe := filepath.Join(home, "Applications", "Lichii.AppImage")
	write(t, exe, []byte("#!/bin/sh\n"), 0o755)
	def, ok := Detect(custom.Env{Home: home})
	if !ok || def.ID != "lichii" || def.Type != TypeName {
		t.Fatalf("detect %+v %v", def, ok)
	}

	// Play time: 8 minutes for the Ocarina of Time title id.
	pt := make([]byte, 32)
	binary.LittleEndian.PutUint64(pt, 0x0400486024dec000)
	binary.LittleEndian.PutUint64(pt[8:], 480)
	binary.LittleEndian.PutUint64(pt[16:], 0x040074a01bf12000)
	binary.LittleEndian.PutUint64(pt[24:], 30)
	write(t, filepath.Join(home, ".local", "share", "lichii", "play_time", "playtime.bin"), pt, 0o644)
	write(t, filepath.Join(home, ".local", "share", "lichii", "keys", "prod.keys"), nil, 0o644)
	write(t, filepath.Join(home, ".local", "share", "lichii", "log", "eden_log.txt"),
		[]byte("[   0.002191] Frontend <Info> qt_common/qt_common.cpp:251:Init: Lichii Version: Lichii Development Build | nx2-build-177\n"), 0o644)

	env := custom.Env{Home: home, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	hooks := Prepare(&def, env)
	if def.Executable != exe || def.Command != DefaultCommand || len(def.Scan) != 1 {
		t.Fatalf("defaults %+v", def)
	}
	r := def.Scan[0]
	if r.Path != roms || r.Label != "Switch 2" || r.Platform != "switch2" || !*r.Recursive || !*r.SkipUpdates {
		t.Errorf("root %+v", r)
	}
	if err := def.Validate(nil); err != nil {
		t.Fatal(err)
	}
	p := custom.New(def, env, hooks)
	games, _ := p.Games(context.Background(), provider.ListOptions{})
	if len(games) != 1 || games[0].Name != "Ocarina of Time" || games[0].PlaytimeMinutes != 8 {
		t.Fatalf("games %+v", games)
	}
	plan, err := p.LaunchPlan(context.Background(), games[0].ID, provider.SunshineEnv{})
	if err != nil || !reflect.DeepEqual(plan.Command, []string{exe, "-f", "-g", filepath.Join(roms, "Ocarina of Time [0400486024dec000][v131072].nup")}) {
		t.Errorf("plan %v %v", plan.Command, err)
	}
	st := p.Status(context.Background()).(map[string]any)
	if st["version"] != "Lichii Development Build | nx2-build-177" || st["keys"].(map[string]bool)["prod.keys"] != true {
		t.Errorf("status %+v", st)
	}

	// Explicit folders keep their settings and get the defaults they lack.
	def2 := custom.Definition{ID: "lichii", Type: TypeName, Scan: []custom.ScanRoot{{Path: "/mnt/roms/switch", CleanNames: custom.Bool(false)}}}
	Prepare(&def2, env)
	if r := def2.Scan[0]; r.Label != "Switch" || *r.CleanNames || !*r.SkipUpdates || len(r.Extensions) == 0 {
		t.Errorf("explicit root %+v", r)
	}
}
