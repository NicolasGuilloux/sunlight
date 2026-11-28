//go:build !linux && !windows

package steam

import "path/filepath"

// candidateRoots covers macOS so the service can be developed and tried on a
// Mac; it is not a supported target.
func candidateRoots() []string {
	return []string{filepath.Join(homeDir(), "Library", "Application Support", "Steam")}
}
