package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/steam"
)

func TestHoistFlags(t *testing.T) {
	got := hoistFlags([]string{"approve", "1234", "--data-dir", "/data", "abcd"})
	want := []string{"--data-dir", "/data", "approve", "1234", "abcd"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	got = hoistFlags([]string{"--data-dir=/d", "list"})
	if !reflect.DeepEqual(got, []string{"--data-dir=/d", "list"}) {
		t.Errorf("got %v", got)
	}
}

func TestReadSunshineID(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sunshine_state.json")
	os.WriteFile(p, []byte(`{"root":{"uniqueid":"0123-ABCD","named_devices":[]}}`), 0o644)
	if id := readSunshineID(p, ""); id != "0123-ABCD" {
		t.Errorf("id = %q", id)
	}
	if id := readSunshineID(filepath.Join(t.TempDir(), "missing.json"), ""); id != "" {
		t.Errorf("missing file: %q", id)
	}
}

func TestEnvFlags(t *testing.T) {
	t.Setenv("SUNLIGHT_STEAM_ID", "765")
	key := filepath.Join(t.TempDir(), "key")
	os.WriteFile(key, []byte("SECRET\n"), 0o600)
	t.Setenv("SUNLIGHT_STEAM_API_KEY_FILE", key)
	cfg, err := parseServe([]string{"--listen", ":1234"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SteamID != "765" || cfg.SteamAPIKey != "SECRET" || cfg.Listen != ":1234" || !cfg.MDNS {
		t.Errorf("cfg = %+v", cfg)
	}
}

func TestEngineResolutionFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []steam.Engine
	}{
		{nil, steam.Engines},
		{[]string{"--steam-unity-resolution=false"}, []steam.Engine{steam.EngineUnreal, steam.EngineSource, steam.EngineGodot}},
		{[]string{"--steam-engine-resolution=source,unity"}, []steam.Engine{steam.EngineSource, steam.EngineUnity}},
		{[]string{"--steam-engine-resolution=unity", "--steam-unity-resolution=false"}, []steam.Engine{}},
		{[]string{"--steam-engine-resolution=none"}, []steam.Engine{}},
	} {
		cfg, err := parseServe(tc.args)
		if err != nil {
			t.Fatalf("%q: %v", tc.args, err)
		}
		if !reflect.DeepEqual(cfg.SteamResEngines, tc.want) {
			t.Errorf("%q: engines %q, want %q", tc.args, cfg.SteamResEngines, tc.want)
		}
	}
	if _, err := parseServe([]string{"--steam-engine-resolution=cryengine"}); err == nil {
		t.Error("unknown engine accepted")
	}
}
