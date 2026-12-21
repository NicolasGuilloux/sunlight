package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLaunchShellArgv(t *testing.T) {
	cmd := "/steam/steam-launch-wrapper -- /steam/reaper SteamLaunch AppId=7 -- '/games/Game/game.x86_64' '-w' '2560'"
	if got, want := launchShellArgv(nil, []string{cmd}), []string{"/bin/sh", "-c", cmd}; !reflect.DeepEqual(got, want) {
		t.Errorf("no wrapper: %q", got)
	}
	wrapper := []string{"/bin/gamescope", "-W", "2560", "-H", "1440", "-f"}
	want := []string{"/bin/gamescope", "-W", "2560", "-H", "1440", "-f", "--", "/bin/sh", "-c", cmd}
	if got := launchShellArgv(wrapper, []string{cmd}); !reflect.DeepEqual(got, want) {
		t.Errorf("wrapper: %q", got)
	}
	if len(wrapper) != 6 {
		t.Error("wrapper changed")
	}
}

func TestWithRuntimeDir(t *testing.T) {
	ok := t.TempDir()
	env := []string{"HOME=/h", "XDG_RUNTIME_DIR=" + ok}
	if got := withRuntimeDir(env); !reflect.DeepEqual(got, env) {
		t.Errorf("usable dir replaced: %q", got)
	}
	// steam-headless: the folder does not exist in the client's namespace
	got := withRuntimeDir([]string{"XDG_RUNTIME_DIR=" + filepath.Join(ok, "missing"), "HOME=/h"})
	if len(got) != 2 || got[0] != "HOME=/h" || !strings.HasPrefix(got[1], "XDG_RUNTIME_DIR=") {
		t.Fatalf("env %q", got)
	}
	dir := strings.TrimPrefix(got[1], "XDG_RUNTIME_DIR=")
	defer os.RemoveAll(dir)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("runtime dir %s: %v %v", dir, fi, err)
	}
}
