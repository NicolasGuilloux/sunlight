// Package lichii adds the Lichii emulator (Nintendo Switch and Switch 2, a
// fork of Eden/yuzu, distributed as an AppImage) as a custom provider type.
//
// A definition with "type": "lichii" gets these defaults: the AppImage found
// in ~/Applications, the game folders of Lichii's own qt-config.ini, the
// Switch file extensions, update and DLC files skipped, cleaned names, the
// artwork of Steam ROM Manager shortcuts, and `{exe} -f -g {path}` (fullscreen,
// start the game) as the command. It also reads Lichii's play time.
package lichii

import (
	"bufio"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/custom"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// TypeName is the definition type.
const TypeName = "lichii"

// Extensions are the game files Lichii opens.
var Extensions = []string{".nsp", ".xci", ".nsz", ".xcz", ".nup", ".nx"}

// DefaultCommand starts a game fullscreen.
const DefaultCommand = "{exe} -f -g {path}"

// Type registers Lichii with the custom provider manager.
func Type() custom.Type {
	return custom.Type{
		Name: TypeName,
		Description: "Lichii, Nintendo Switch and Switch 2 emulator (AppImage). Defaults: executable from ~/Applications, " +
			"game folders from Lichii's qt-config.ini, Switch extensions, updates and DLC skipped, cleaned names, " +
			"Steam ROM Manager artwork, command `" + DefaultCommand + "`, play time from Lichii.",
		Label:   "Lichii (Switch emulator)",
		Prepare: Prepare,
		Detect:  Detect,
		Form:    form,
	}
}

// form explains which settings Lichii fills by itself.
func form(f *custom.Form) {
	if s := f.Section("launch"); s != nil {
		s.Help = "Empty settings use Lichii's: the AppImage found in ~/Applications and the command `" + DefaultCommand + "`."
	}
	if s := f.Section("scan"); s != nil {
		s.Help = "Without folders here, Sunlight uses the game folders configured in Lichii. Updates and DLC are skipped and names cleaned."
		if fld := s.Field("extensions"); fld != nil {
			fld.Placeholder = strings.Join(Extensions, ", ")
		}
	}
}

// Detect finds an installed Lichii.
func Detect(env custom.Env) (custom.Definition, bool) {
	if FindExecutable(env.Home) == "" {
		return custom.Definition{}, false
	}
	return custom.Definition{ID: "lichii", Name: "Lichii", Type: TypeName}, true
}

// Prepare fills the empty fields of def with Lichii's defaults.
func Prepare(def *custom.Definition, env custom.Env) custom.Hooks {
	if def.Name == "" {
		def.Name = "Lichii"
	}
	if def.Executable == "" {
		def.Executable = FindExecutable(env.Home)
	}
	if def.Command == "" {
		def.Command = DefaultCommand
	}
	if def.SteamShortcutArt == nil {
		def.SteamShortcutArt = custom.Bool(true)
	}
	if len(def.Scan) == 0 {
		for _, d := range ConfigGameDirs(configPath(env.Home)) {
			def.Scan = append(def.Scan, custom.ScanRoot{Path: d.Path, Recursive: custom.Bool(d.Deep)})
		}
	}
	for i := range def.Scan {
		r := &def.Scan[i]
		label, platform := guess(r.Path)
		if r.Label == "" {
			r.Label = label
		}
		if r.Platform == "" {
			r.Platform = platform
		}
		if len(r.Extensions) == 0 {
			r.Extensions = Extensions
		}
		if r.SkipUpdates == nil {
			r.SkipUpdates = custom.Bool(true)
		}
		if r.CleanNames == nil {
			r.CleanNames = custom.Bool(true)
		}
	}
	pt := &playTime{path: filepath.Join(dataDir(env.Home), "play_time", "playtime.bin")}
	exe := def.Executable
	return custom.Hooks{
		Decorate: func(g *provider.Game, path, titleID string) {
			if secs := pt.seconds(titleID); secs > 0 {
				g.PlaytimeMinutes = max(1, secs/60)
			}
		},
		Status: func() map[string]any { return status(env.Home, exe) },
	}
}

func guess(path string) (label, platform string) {
	p := strings.ToLower(path)
	if strings.Contains(p, "switch2") || strings.Contains(p, "switch 2") || strings.Contains(p, "switch-2") {
		return "Switch 2", "switch2"
	}
	return "Switch", "switch"
}

func configPath(home string) string { return filepath.Join(home, ".config", "lichii", "qt-config.ini") }
func dataDir(home string) string    { return filepath.Join(home, ".local", "share", "lichii") }

// FindExecutable looks for the Lichii AppImage: the newest
// ~/Applications/Lichii*.AppImage, then ~/.local/bin, then PATH.
func FindExecutable(home string) string {
	var cands []string
	for _, pat := range []string{
		filepath.Join(home, "Applications", "[Ll]ichii*.AppImage"),
		filepath.Join(home, ".local", "bin", "[Ll]ichii*.AppImage"),
		filepath.Join(home, ".local", "bin", "lichii"),
	} {
		m, _ := filepath.Glob(pat)
		cands = append(cands, m...)
	}
	var best string
	var bestTime time.Time
	for _, c := range cands {
		st, err := os.Stat(c)
		if err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
			continue
		}
		if best == "" || st.ModTime().After(bestTime) {
			best, bestTime = c, st.ModTime()
		}
	}
	if best != "" {
		return best
	}
	if p, err := exec.LookPath("lichii"); err == nil {
		return p
	}
	return ""
}

// GameDir is a game folder of Lichii's configuration.
type GameDir struct {
	Path string
	Deep bool // deep_scan: subfolders too
}

var reGameDir = regexp.MustCompile(`^Paths\\gamedirs\\(\d+)\\(path|deep_scan)=(.*)$`)

// ConfigGameDirs reads Paths\gamedirs from qt-config.ini. The virtual
// entries (SDMC, UserNAND, SysNAND) are skipped.
func ConfigGameDirs(path string) []GameDir {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	byIndex := map[int]*GameDir{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		m := reGameDir.FindStringSubmatch(strings.TrimSpace(sc.Text()))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		d := byIndex[n]
		if d == nil {
			d = &GameDir{}
			byIndex[n] = d
		}
		switch m[2] {
		case "path":
			d.Path = strings.Trim(m[3], `"`)
		case "deep_scan":
			d.Deep = m[3] == "true"
		}
	}
	idx := make([]int, 0, len(byIndex))
	for n := range byIndex {
		idx = append(idx, n)
	}
	sort.Ints(idx)
	var out []GameDir
	for _, n := range idx {
		if d := byIndex[n]; filepath.IsAbs(d.Path) {
			out = append(out, *d)
		}
	}
	return out
}

// playTime reads play_time/playtime.bin: 16-byte records of a little-endian
// title id and a number of seconds.
type playTime struct {
	path string

	mu    sync.Mutex
	mtime time.Time
	byID  map[string]int64
}

func (p *playTime) seconds(titleID string) int64 {
	if titleID == "" {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st, err := os.Stat(p.path)
	if err != nil {
		return 0
	}
	if !st.ModTime().Equal(p.mtime) {
		p.mtime = st.ModTime()
		p.byID = ReadPlayTime(p.path)
	}
	return p.byID[strings.ToLower(titleID)]
}

// ReadPlayTime parses playtime.bin into seconds by lowercase title id.
func ReadPlayTime(path string) map[string]int64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]int64{}
	for i := 0; i+16 <= len(b); i += 16 {
		id := binary.LittleEndian.Uint64(b[i:])
		secs := binary.LittleEndian.Uint64(b[i+8:])
		out[leftPad(strconv.FormatUint(id, 16))] = int64(secs)
	}
	return out
}

func leftPad(s string) string {
	for len(s) < 16 {
		s = "0" + s
	}
	return s
}

var reVersion = regexp.MustCompile(`Lichii Version: (.+)$`)

// status reports what an owner wants to check: the AppImage, the version,
// the keys.
func status(home, exe string) map[string]any {
	st := map[string]any{"config": configPath(home)}
	keys := map[string]bool{}
	for _, k := range []string{"prod.keys", "title.keys"} {
		_, err := os.Stat(filepath.Join(dataDir(home), "keys", k))
		keys[k] = err == nil
	}
	st["keys"] = keys
	logs, _ := filepath.Glob(filepath.Join(dataDir(home), "log", "*_log.txt"))
	for _, l := range logs {
		if v := firstMatch(l, reVersion); v != "" {
			st["version"] = v
			break
		}
	}
	if exe == "" {
		st["hint"] = "Lichii AppImage not found: set \"executable\" in the provider definition"
	}
	return st
}

func firstMatch(path string, re *regexp.Regexp) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 0; n < 50 && sc.Scan(); n++ {
		if m := re.FindStringSubmatch(sc.Text()); m != nil {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}
