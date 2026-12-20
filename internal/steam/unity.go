package steam

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// IsUnityGame says whether the game installed in dir is built with Unity:
// a Unity player library (UnityPlayer.so on Linux, UnityPlayer.dll on
// Windows, run through Proton or not) or a "<game>_Data" folder holding
// Unity's data files, at the root of dir or one folder down. Older players
// are linked into the executable, hence the data folder check.
func IsUnityGame(dir string) bool {
	return dir != "" && unityIn(dir, 1)
}

func unityIn(dir string, depth int) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if strings.EqualFold(name, "UnityPlayer.so") || strings.EqualFold(name, "UnityPlayer.dll") {
			return true
		}
		if e.IsDir() && strings.HasSuffix(name, "_Data") && unityData(filepath.Join(dir, name)) {
			return true
		}
	}
	if depth == 0 {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && unityIn(filepath.Join(dir, e.Name()), depth-1) {
			return true
		}
	}
	return false
}

// unityData: files every Unity player data folder has, depending on the
// Unity version and build options.
func unityData(dir string) bool {
	for _, f := range []string{"globalgamemanagers", "mainData", "data.unity3d"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// unityScreenArgs are the Unity player options that set the resolution at
// start, over the one the game saved in its preferences. Nil without a
// stream resolution, or when the other arguments already set the screen
// size. No -screen-fullscreen: the game keeps its own full screen setting,
// and on Mewenn that option made Hollow Knight: Silksong lose its saved
// language (language selection screen at every start, menus in English).
func unityScreenArgs(env provider.SunshineEnv, other []string) []string {
	if env.Width <= 0 || env.Height <= 0 {
		return nil
	}
	for _, a := range other {
		if a == "-screen-width" || a == "-screen-height" {
			return nil
		}
	}
	return []string{
		"-screen-width", strconv.Itoa(env.Width),
		"-screen-height", strconv.Itoa(env.Height),
	}
}
