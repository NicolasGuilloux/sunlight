package steam

import (
	"os"
	"time"

	"golang.org/x/sys/windows/registry"
)

// clientSince: the launch check (Watch.AckLog) is not done on Windows,
// where the client's console log was not checked.
var clientSince = func(string) time.Time { return time.Time{} }

// clientLaunchShell: STEAM_GAME_LAUNCH_SHELL is a Linux client variable.
var clientLaunchShell = func() (string, bool) { return "", false }

// killClient ends the client process (Windows has no polite signal).
var killClient = func(pid int, _ bool) {
	if p, err := os.FindProcess(pid); err == nil {
		p.Kill()
	}
}

// clientProcess is the pid of the running Steam client
// (HKCU\Software\Valve\Steam\ActiveProcess\pid, 0 when it is not running).
var clientProcess = func(string) int {
	return int(regDWORD(`Software\Valve\Steam\ActiveProcess`, "pid"))
}

// runningGame is the app id of the running Steam game
// (HKCU\Software\Valve\Steam\RunningAppID), else 0.
var runningGame = func(string) uint32 {
	return uint32(regDWORD(`Software\Valve\Steam`, "RunningAppID"))
}

func regDWORD(path, name string) uint64 {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err != nil {
		return 0
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(name)
	if err != nil {
		return 0
	}
	return v
}
