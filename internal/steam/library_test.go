package steam

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/catalog"
	"github.com/NicolasGuilloux/sunlight/internal/steam/steamtest"
)

func TestParseLibraryFoldersCurrentFormat(t *testing.T) {
	data, err := os.ReadFile("../vdf/testdata/libraryfolders.vdf")
	if err != nil {
		t.Fatal(err)
	}
	libs, err := ParseLibraryFolders(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(libs) != 2 {
		t.Fatalf("got %d libraries", len(libs))
	}
	if libs[1].Path != "/mnt/games/SteamLibrary" || libs[1].Label != "Games SSD" {
		t.Errorf("library 1 = %+v", libs[1])
	}
	if libs[1].Apps[570] != 39811234567 || len(libs[0].Apps) != 2 {
		t.Errorf("apps not parsed: %+v", libs)
	}
}

func TestParseLibraryFoldersLegacyFormat(t *testing.T) {
	src := `"LibraryFolders"
{
	"TimeNextStatsReport"		"1569000000"
	"ContentStatsID"		"-123456789"
	"1"		"D:\\SteamLibrary"
	"2"		"E:\\Games\\Steam"
}`
	libs, err := ParseLibraryFolders([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(libs) != 2 || libs[0].Path != `D:\SteamLibrary` || libs[1].Path != `E:\Games\Steam` {
		t.Errorf("libs = %+v", libs)
	}
}

func TestLibraryFoldersIncludesRootAndMaps(t *testing.T) {
	in := steamtest.New(t, []string{"570"}, []string{"1145360"})
	libs, err := LibraryFolders(in.Root, PathMapper{})
	if err != nil {
		t.Fatal(err)
	}
	if len(libs) != 2 || libs[0].Path != in.Root || libs[1].Path != in.Extra || libs[1].Label != "Games" {
		t.Fatalf("libs = %+v", libs)
	}

	// Missing libraryfolders.vdf: the root is still a library.
	empty := t.TempDir()
	os.MkdirAll(filepath.Join(empty, "steamapps"), 0o755)
	libs, err = LibraryFolders(empty, PathMapper{})
	if err != nil || len(libs) != 1 || libs[0].Path != empty {
		t.Fatalf("fresh install: libs=%+v err=%v", libs, err)
	}
}

func TestPathMapper(t *testing.T) {
	pm, err := ParsePathMap([]string{"/mnt/games=/data/games"})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"/mnt/games":                 "/data/games",
		"/mnt/games/SteamLibrary":    "/data/games/SteamLibrary",
		"/mnt/gamesX/SteamLibrary":   "/mnt/gamesX/SteamLibrary",
		"/home/default/.steam/steam": "/home/default/.steam/steam",
	} {
		if got := pm.Map(in); got != want {
			t.Errorf("Map(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := ParsePathMap([]string{"nope"}); err == nil {
		t.Error("expected error for invalid rule")
	}
}

func TestReadAppManifests(t *testing.T) {
	cases := []struct {
		id        string
		name      string
		state     catalog.State
		installed bool
		percent   float64
	}{
		{"570", "Dota 2", catalog.StateInstalled, true, 0},
		{"1145360", "Hades", catalog.StateQueued, false, 50},
		{"413150", "Stardew Valley", catalog.StatePaused, true, 40},
		{"1091500", "Cyberpunk 2077", catalog.StateUpdateRequired, true, 0},
	}
	for _, c := range cases {
		m, err := ReadAppManifest(filepath.Join(steamtest.Fixtures(), "appmanifest_"+c.id+".acf"))
		if err != nil {
			t.Fatal(err)
		}
		if m.Name != c.name || m.State() != c.state || m.Installed() != c.installed {
			t.Errorf("%s: name=%q state=%s installed=%v (flags %s)", c.id, m.Name, m.State(), m.Installed(), m.StateFlags)
		}
		if p := m.Progress().Percent; int(p) != int(c.percent) {
			t.Errorf("%s: percent = %.1f, want %.1f", c.id, p, c.percent)
		}
	}
}

func TestParseAppManifestErrors(t *testing.T) {
	for _, src := range []string{`"Other" { }`, `"AppState" { "appid" "x" }`, `"AppState" {`} {
		if _, err := ParseAppManifest([]byte(src)); err == nil {
			t.Errorf("expected error for %q", src)
		}
	}
}

func TestStateFlags(t *testing.T) {
	for flags, want := range map[StateFlags]catalog.State{
		0:                                       catalog.StateNotInstalled,
		FlagUninstalled:                         catalog.StateNotInstalled,
		FlagFullyInstalled:                      catalog.StateInstalled,
		FlagFullyInstalled | FlagAppRunning:     catalog.StateInstalled,
		FlagUpdateRequired | FlagFullyInstalled: catalog.StateUpdateRequired,
		FlagUpdateRequired | FlagUpdateStarted:  catalog.StateQueued,
		FlagUpdateRequired | FlagUpdateStarted | FlagDownloading:   catalog.StateDownloading,
		FlagUpdateRequired | FlagUpdateRunning:                     catalog.StateDownloading,
		FlagFullyInstalled | FlagUpdateRequired | FlagUpdatePaused: catalog.StatePaused,
		FlagFullyInstalled | FlagUninstalling:                      catalog.StateUninstalling,
	} {
		if got := flags.State(); got != want {
			t.Errorf("%d (%s) -> %s, want %s", flags, flags, got, want)
		}
	}
	if s := StateFlags(1542).String(); s != "UpdateRequired|FullyInstalled|UpdatePaused|UpdateStarted" {
		t.Errorf("String() = %s", s)
	}
}
