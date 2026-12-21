package steam

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunningGameAndClientProcess(t *testing.T) {
	dir := t.TempDir()
	orig := procDir
	procDir = dir
	t.Cleanup(func() { procDir = orig })
	write := func(pid, cmdline string) {
		os.MkdirAll(filepath.Join(dir, pid), 0o755)
		os.WriteFile(filepath.Join(dir, pid, "cmdline"), []byte(cmdline), 0o644)
	}
	write("10", "/home/u/.local/share/Steam/ubuntu12_32/steam\x00-silent\x00")
	write("11", "/bin/game\x00AppId=99\x00") // not a reaper
	if id := runningGame(""); id != 0 {
		t.Errorf("running game %d with no reaper", id)
	}
	write("12", "/home/u/.local/share/Steam/ubuntu12_32/reaper\x00SteamLaunch\x00AppId=1030300\x00--\x00/game\x00AppId=5\x00")
	if id := runningGame(""); id != 1030300 {
		t.Errorf("running game %d", id)
	}
	if reaperAppID([]byte("reaper\x00SteamLaunch\x00--\x00AppId=5\x00")) != 0 {
		t.Error("app id read after --")
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	if p := clientProcess(""); p != 0 {
		t.Errorf("client %d without steam.pid", p)
	}
	os.MkdirAll(filepath.Join(home, ".steam"), 0o755)
	os.WriteFile(filepath.Join(home, ".steam", "steam.pid"), []byte("10\n"), 0o644)
	if p := clientProcess(""); p != 10 {
		t.Errorf("client %d, want 10", p)
	}
	os.WriteFile(filepath.Join(home, ".steam", "steam.pid"), []byte("77\n"), 0o644)
	if p := clientProcess(""); p != 0 {
		t.Errorf("client %d for a dead pid", p)
	}
}

// The launch shell of the client is read from its environment
// (STEAM_GAME_LAUNCH_SHELL, --steam-gamescope).
func TestClientLaunchShell(t *testing.T) {
	dir := t.TempDir()
	orig := procDir
	procDir = dir
	t.Cleanup(func() { procDir = orig })
	home := t.TempDir()
	t.Setenv("HOME", home)
	if _, known := clientLaunchShell(); known {
		t.Error("known without steam.pid")
	}
	os.MkdirAll(filepath.Join(home, ".steam"), 0o755)
	os.WriteFile(filepath.Join(home, ".steam", "steam.pid"), []byte("10\n"), 0o644)
	if _, known := clientLaunchShell(); known {
		t.Error("known without the client process (sidecar)")
	}
	os.MkdirAll(filepath.Join(dir, "10"), 0o755)
	os.WriteFile(filepath.Join(dir, "10", "environ"), []byte("HOME=/home/u\x00DISPLAY=:0\x00"), 0o644)
	if shell, known := clientLaunchShell(); !known || shell != "" {
		t.Errorf("shell %q, known %v; want none, known", shell, known)
	}
	os.WriteFile(filepath.Join(dir, "10", "environ"), []byte("HOME=/home/u\x00STEAM_GAME_LAUNCH_SHELL=/nix/store/x-shell\x00DISPLAY=:0\x00"), 0o644)
	if shell, known := clientLaunchShell(); !known || shell != "/nix/store/x-shell" {
		t.Errorf("shell %q, known %v", shell, known)
	}
}
