package steam

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

// candidateRoots reads HKCU\Software\Valve\Steam\SteamPath (written by the
// client, with forward slashes), then the HKLM install path, then defaults.
func candidateRoots() []string {
	var out []string
	if p := regString(registry.CURRENT_USER, `Software\Valve\Steam`, "SteamPath"); p != "" {
		out = append(out, filepath.FromSlash(p))
	}
	for _, k := range []string{`SOFTWARE\WOW6432Node\Valve\Steam`, `SOFTWARE\Valve\Steam`} {
		if p := regString(registry.LOCAL_MACHINE, k, "InstallPath"); p != "" {
			out = append(out, p)
		}
	}
	if pf := os.Getenv("ProgramFiles(x86)"); pf != "" {
		out = append(out, filepath.Join(pf, "Steam"))
	}
	out = append(out, `C:\Program Files (x86)\Steam`, `C:\Program Files\Steam`)
	return out
}

func regString(root registry.Key, path, name string) string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	return v
}

// steamExe returns the Steam client executable (HKCU SteamExe or root\steam.exe).
func steamExe(root string) string {
	if p := regString(registry.CURRENT_USER, `Software\Valve\Steam`, "SteamExe"); p != "" {
		return filepath.FromSlash(p)
	}
	return filepath.Join(root, "steam.exe")
}
