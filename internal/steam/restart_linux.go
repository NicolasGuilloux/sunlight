package steam

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// procDir is /proc; tests point it to a fake tree.
var procDir = "/proc"

// clientProcess is the pid of the running Steam client (~/.steam/steam.pid,
// when that process exists in our PID namespace), else 0.
var clientProcess = func(string) int {
	pid := clientPID()
	if pid <= 0 {
		return 0
	}
	if _, err := os.Stat(filepath.Join(procDir, strconv.Itoa(pid))); err != nil {
		return 0
	}
	return pid
}

// clientLaunchShell is the STEAM_GAME_LAUNCH_SHELL of the running Steam
// client; known is false when no client process is visible here (none
// runs, or it lives in another PID namespace).
var clientLaunchShell = func() (shell string, known bool) {
	pid := clientPID()
	if pid <= 0 {
		return "", false
	}
	env, err := os.ReadFile(filepath.Join(procDir, strconv.Itoa(pid), "environ"))
	if err != nil {
		return "", false
	}
	for _, kv := range bytes.Split(env, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte("STEAM_GAME_LAUNCH_SHELL=")); ok {
			return string(v), true
		}
	}
	return "", true
}

// clientSince is when the running Steam client started (when it wrote
// steam.pid), zero when none runs. Only Linux clients log the launch
// commands where the runner checks them (Watch.AckLog).
var clientSince = func(root string) time.Time {
	if clientProcess(root) == 0 {
		return time.Time{}
	}
	fi, err := os.Stat(filepath.Join(homeDir(), ".steam", "steam.pid"))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// killClient asks the client process to quit (SIGTERM), or kills it.
var killClient = func(pid int, force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	syscall.Kill(pid, sig)
}

// runningGame is the app id of a running Steam game (a process
// `reaper SteamLaunch AppId=<appid> -- ...`), else 0.
var runningGame = func(string) uint32 {
	entries, err := os.ReadDir(procDir)
	if err != nil {
		return 0
	}
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		cmd, err := os.ReadFile(filepath.Join(procDir, e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		if id := reaperAppID(cmd); id != 0 {
			return id
		}
	}
	return 0
}

// reaperAppID parses a reaper command line ("...reaper SteamLaunch
// AppId=<appid> -- game..."), 0 for any other.
func reaperAppID(cmdline []byte) uint32 {
	launch, id := false, uint64(0)
	for _, a := range bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0}) {
		if bytes.Equal(a, []byte("--")) {
			break
		}
		launch = launch || bytes.Equal(a, []byte("SteamLaunch"))
		if v, ok := strings.CutPrefix(string(a), "AppId="); ok {
			id, _ = strconv.ParseUint(v, 10, 32)
		}
	}
	if !launch {
		return 0
	}
	return uint32(id)
}
