package custom

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// Shortcut is a non-Steam game added to the Steam library, by the user or
// by Steam ROM Manager. Its artwork lives in userdata/<id>/config/grid.
type Shortcut struct {
	AppID         uint32
	Name          string
	Exe           string
	LaunchOptions string
	GridDir       string
}

// ReadShortcuts parses userdata/*/config/shortcuts.vdf under steamRoot.
func ReadShortcuts(steamRoot string) []Shortcut {
	if steamRoot == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(steamRoot, "userdata", "*", "config", "shortcuts.vdf"))
	var out []Shortcut
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		root, _, err := vdf.BinaryDecoder{}.Decode(data)
		if err != nil && root == nil {
			continue
		}
		list := root.Child("shortcuts")
		if list == nil {
			continue
		}
		grid := filepath.Join(filepath.Dir(f), "grid")
		for _, sc := range list.Children {
			id := sc.Int64("appid")
			if id == 0 {
				continue
			}
			out = append(out, Shortcut{
				AppID:         uint32(int32(id)), // stored as a signed int32
				Name:          sc.String("AppName"),
				Exe:           sc.String("Exe"),
				LaunchOptions: sc.String("LaunchOptions"),
				GridDir:       grid,
			})
		}
	}
	return out
}

// Artwork returns the images Steam has for the shortcut.
func (s Shortcut) Artwork() provider.Artwork {
	id := strconv.FormatUint(uint64(s.AppID), 10)
	find := func(suffix string) string {
		for _, ext := range []string{".png", ".jpg", ".jpeg", ".webp"} {
			p := filepath.Join(s.GridDir, id+suffix+ext)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				return p
			}
		}
		return ""
	}
	return provider.Artwork{
		Portrait: find("p"),
		Hero:     find("_hero"),
		Logo:     find("_logo"),
		Header:   find(""),
		Icon:     find("_icon"),
	}
}

// shortcutIndex caches the shortcuts of a Steam root, re-read when a
// shortcuts.vdf changes.
type shortcutIndex struct {
	root string

	mu      sync.Mutex
	stamp   string
	checked time.Time
	list    []Shortcut
}

func (x *shortcutIndex) get() []Shortcut {
	x.mu.Lock()
	defer x.mu.Unlock()
	if time.Since(x.checked) < 10*time.Second {
		return x.list
	}
	x.checked = time.Now()
	files, _ := filepath.Glob(filepath.Join(x.root, "userdata", "*", "config", "shortcuts.vdf"))
	var stamp strings.Builder
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			stamp.WriteString(f + st.ModTime().String() + ";")
		}
	}
	if stamp.String() != x.stamp {
		x.stamp = stamp.String()
		x.list = ReadShortcuts(x.root)
	}
	return x.list
}

// artworkFor returns the artwork of the shortcut whose command mentions path.
func (x *shortcutIndex) artworkFor(path string) provider.Artwork {
	if x == nil || x.root == "" || path == "" {
		return provider.Artwork{}
	}
	for _, s := range x.get() {
		if strings.Contains(s.LaunchOptions+s.Exe, path) {
			if a := s.Artwork(); !a.Empty() {
				return a
			}
		}
	}
	return provider.Artwork{}
}
