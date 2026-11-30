//go:build !linux && !windows

package steam

import "time"

// Restarting the client is implemented for Linux and Windows: elsewhere the
// client is never seen running, and no game either.
var (
	clientProcess = func(string) int { return 0 }
	runningGame   = func(string) uint32 { return 0 }
	clientSince   = func(string) time.Time { return time.Time{} }
	killClient    = func(int, bool) {}
)
