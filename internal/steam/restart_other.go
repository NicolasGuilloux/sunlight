//go:build !linux && !windows

package steam

import "time"

// Restarting the client is implemented for Linux and Windows: elsewhere the
// client is never seen running, and no game either.
var (
	clientProcess = func(string) int { return 0 }
	runningGame   = func(string) uint32 { return 0 }
	clientSince   = func(string) time.Time { return time.Time{} }
	// STEAM_GAME_LAUNCH_SHELL is a Linux client variable
	clientLaunchShell = func() (string, bool) { return "", false }
	killClient        = func(int, bool) {}
)
