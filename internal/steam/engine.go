package steam

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Engine is a game engine whose games take their resolution from launch
// arguments (Config.ResolutionEngines).
type Engine string

const (
	EngineUnity  Engine = "unity"
	EngineUnreal Engine = "unreal"
	EngineSource Engine = "source"
	EngineGodot  Engine = "godot"
)

// Engines lists the known engines, in the order DetectEngine tries them.
var Engines = []Engine{EngineUnity, EngineUnreal, EngineSource, EngineGodot}

// ParseEngines reads a list of engines: "all", "none" (or ""), or engine
// names separated by commas.
func ParseEngines(s string) ([]Engine, error) {
	switch strings.TrimSpace(s) {
	case "all":
		return slices.Clone(Engines), nil
	case "", "none":
		return []Engine{}, nil
	}
	var out []Engine
	for _, name := range strings.Split(s, ",") {
		e := Engine(strings.ToLower(strings.TrimSpace(name)))
		if !slices.Contains(Engines, e) {
			return nil, fmt.Errorf("unknown engine %q: want all, none, or a list of %s", name, joinEngines(Engines))
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out, nil
}

func joinEngines(es []Engine) string {
	s := make([]string, len(es))
	for i, e := range es {
		s[i] = string(e)
	}
	return strings.Join(s, ",")
}

// DetectEngine says which engine the game installed in dir is built with,
// from its files; "" when it is none of Engines. Unity is tried first, then
// Unreal, Source and Godot. Each check looks at a few folders only (the
// root and one folder down, Source 2's game/<mod>), so it is cheap enough to
// run at every launch.
func DetectEngine(dir string) Engine {
	if dir == "" {
		return ""
	}
	switch {
	case unityIn(dir, 1):
		return EngineUnity
	case unrealIn(dir, 1):
		return EngineUnreal
	case sourceIn(dir):
		return EngineSource
	case godotIn(dir, 1):
		return EngineGodot
	}
	return ""
}

// resolutionArgs are the launch arguments that start a game of engine e at
// the stream resolution, over the one the game saved. Nil without a stream
// resolution, for an unknown engine, or when the other arguments (the
// user's --steam-launch-args) already set the size.
func resolutionArgs(e Engine, env provider.SunshineEnv, other []string) []string {
	if env.Width <= 0 || env.Height <= 0 {
		return nil
	}
	w, h := strconv.Itoa(env.Width), strconv.Itoa(env.Height)
	var args []string
	var set func(arg string) bool
	switch e {
	case EngineUnity:
		// No -screen-fullscreen: the game keeps its own full screen
		// setting, and on Mewenn that option made Hollow Knight: Silksong
		// lose its saved language (language selection screen at every
		// start, menus in English).
		args = []string{"-screen-width", w, "-screen-height", h}
		set = func(a string) bool { return a == "-screen-width" || a == "-screen-height" }
	case EngineUnreal:
		// Unreal Engine reads "ResX=" and "ResY=" anywhere in its command
		// line, ignoring case.
		args = []string{"-ResX=" + w, "-ResY=" + h}
		set = func(a string) bool {
			a = strings.ToLower(a)
			return strings.Contains(a, "resx=") || strings.Contains(a, "resy=")
		}
	case EngineSource:
		args = []string{"-w", w, "-h", h}
		set = func(a string) bool { return a == "-w" || a == "-h" || a == "-width" || a == "-height" }
	case EngineGodot:
		args = []string{"--resolution", w + "x" + h}
		set = func(a string) bool { return a == "--resolution" }
	default:
		return nil
	}
	if slices.ContainsFunc(other, set) {
		return nil
	}
	return args
}

// unityIn: a Unity player library (UnityPlayer.so on Linux, UnityPlayer.dll
// on Windows, run through Proton or not) or a "<game>_Data" folder holding
// Unity's data files, in dir or depth folders down. Older players are
// linked into the executable, hence the data folder check.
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
	return depth > 0 && slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return e.IsDir() && unityIn(filepath.Join(dir, e.Name()), depth-1)
	})
}

// unityData: files every Unity player data folder has, depending on the
// Unity version and build options.
func unityData(dir string) bool {
	for _, f := range []string{"globalgamemanagers", "mainData", "data.unity3d"} {
		if exists(filepath.Join(dir, f)) {
			return true
		}
	}
	return false
}

// unrealIn: a packaged Unreal Engine game in dir or depth folders down.
//   - Unreal Engine 4 and 5: Engine/Binaries, <project>/Content/Paks/*.pak,
//     or a <project>/Binaries/<platform>/<project>-<platform>-Shipping
//     executable.
//   - Unreal Engine 3: a Binaries folder next to a <game>/CookedPC* folder
//     (CookedPC, CookedPCConsole, CookedPCConsole_FR...).
func unrealIn(dir string, depth int) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	if isDir(filepath.Join(dir, "Engine", "Binaries")) {
		return true
	}
	binaries := slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.IsDir() && strings.EqualFold(e.Name(), "Binaries") })
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		if hasFile(filepath.Join(sub, "Content", "Paks"), func(n string) bool { return strings.HasSuffix(strings.ToLower(n), ".pak") }) {
			return true
		}
		if platforms, err := os.ReadDir(filepath.Join(sub, "Binaries")); err == nil {
			for _, p := range platforms {
				if p.IsDir() && hasFile(filepath.Join(sub, "Binaries", p.Name()), func(n string) bool { return strings.Contains(n, "-Shipping") }) {
					return true
				}
			}
		}
		if binaries && hasEntry(sub, func(n string, isDir bool) bool { return isDir && strings.HasPrefix(strings.ToLower(n), "cookedpc") }) {
			return true
		}
	}
	return depth > 0 && slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return e.IsDir() && unrealIn(filepath.Join(dir, e.Name()), depth-1)
	})
}

// sourceIn: a Source game (gameinfo.txt in its mod folder, e.g.
// tf/gameinfo.txt) or a Source 2 game (gameinfo.gi, e.g.
// game/dota/gameinfo.gi), with the mod folder one folder down or in game/.
func sourceIn(dir string) bool {
	gameinfo := func(d string) bool {
		return exists(filepath.Join(d, "gameinfo.txt")) || exists(filepath.Join(d, "gameinfo.gi"))
	}
	for _, base := range []string{dir, filepath.Join(dir, "game")} {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && gameinfo(filepath.Join(base, e.Name())) {
				return true
			}
		}
	}
	return false
}

// godotMagic starts a Godot pack (.pck), and ends an executable with an
// embedded pack (Godot 3 and 4).
var godotMagic = []byte("GDPC")

// godotIn: a Godot pack (a .pck starting with Godot's magic; the Wwise
// sound banks of other engines are .pck files too) or an executable with
// an embedded pack, in dir or depth folders down.
func godotIn(dir string, depth int) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		path := filepath.Join(dir, name)
		switch {
		case strings.EqualFold(filepath.Ext(name), ".pck"):
			if fileMagic(path, 0) {
				return true
			}
		case executable(e):
			if fileMagic(path, -int64(len(godotMagic))) {
				return true
			}
		}
	}
	return depth > 0 && slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return e.IsDir() && godotIn(filepath.Join(dir, e.Name()), depth-1)
	})
}

// executable: a Windows executable, a Linux export of Godot (.x86_64,
// .x86_32, .arm64, .arm32), or a file without extension with an execute
// bit. Other files are not read, even with an execute bit (every file has
// one on some Steam libraries).
func executable(e os.DirEntry) bool {
	switch strings.ToLower(filepath.Ext(e.Name())) {
	case ".exe", ".x86_64", ".x86_32", ".arm64", ".arm32":
		return true
	case "":
		info, err := e.Info()
		return err == nil && info.Mode()&0o111 != 0
	}
	return false
}

// fileMagic says whether the file holds godotMagic at offset (from the end
// when negative).
func fileMagic(path string, offset int64) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	whence := io.SeekStart
	if offset < 0 {
		whence = io.SeekEnd
	}
	if _, err := f.Seek(offset, whence); err != nil {
		return false
	}
	buf := make([]byte, len(godotMagic))
	_, err = io.ReadFull(f, buf)
	return err == nil && bytes.Equal(buf, godotMagic)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// hasFile says whether dir holds a file whose name matches.
func hasFile(dir string, match func(name string) bool) bool {
	return hasEntry(dir, func(n string, isDir bool) bool { return !isDir && match(n) })
}

func hasEntry(dir string, match func(name string, isDir bool) bool) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(entries, func(e os.DirEntry) bool { return match(e.Name(), e.IsDir()) })
}
