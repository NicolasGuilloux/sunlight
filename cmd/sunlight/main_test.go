package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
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
