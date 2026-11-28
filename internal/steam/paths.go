package steam

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrSteamNotFound is returned when no Steam installation can be located.
var ErrSteamNotFound = errors.New("steam installation not found")

// FindRoot returns the Steam root directory (the one containing steamapps/).
// An explicit override wins; otherwise platform-specific candidates are tried
// (see candidateRoots in paths_<os>.go).
func FindRoot(override string) (string, error) {
	if override != "" {
		if !isSteamRoot(override) {
			return "", fmt.Errorf("%w: %s has no steamapps directory", ErrSteamNotFound, override)
		}
		return resolve(override), nil
	}
	tried := candidateRoots()
	for _, c := range tried {
		if c != "" && isSteamRoot(c) {
			return resolve(c), nil
		}
	}
	return "", fmt.Errorf("%w (tried %s)", ErrSteamNotFound, strings.Join(tried, ", "))
}

func isSteamRoot(p string) bool {
	fi, err := os.Stat(filepath.Join(p, "steamapps"))
	return err == nil && fi.IsDir()
}

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}
