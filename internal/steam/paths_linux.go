package steam

import "path/filepath"

// candidateRoots lists the usual Steam locations on Linux, including the
// steam-headless default home (/home/default) and the Flatpak install.
func candidateRoots() []string {
	h := homeDir()
	return []string{
		filepath.Join(h, ".steam", "steam"),
		filepath.Join(h, ".local", "share", "Steam"),
		filepath.Join(h, ".steam", "root"),
		filepath.Join(h, ".var", "app", "com.valvesoftware.Steam", ".local", "share", "Steam"),
		"/home/default/.steam/steam",
		"/home/default/.local/share/Steam",
	}
}
