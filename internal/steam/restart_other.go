//go:build !linux && !windows

package steam

// Restarting the client is implemented for Linux and Windows: elsewhere the
// client is never seen running, and no game either.
var (
	clientProcess = func(string) int { return 0 }
	runningGame   = func(string) uint32 { return 0 }
)
