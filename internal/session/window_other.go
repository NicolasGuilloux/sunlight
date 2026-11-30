//go:build !linux && !windows

package session

// newPlatformInspector: window detection exists on Linux (X11) and Windows
// only; elsewhere game.ready comes at the deadline.
func newPlatformInspector() (WindowInspector, error) { return nil, errNoDisplay }
