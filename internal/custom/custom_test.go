package custom

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestNames(t *testing.T) {
	for in, want := range map[string]string{
		"Metroid Dread V2.1.0 Eur SuperXCi - CLC.xci":                         "Metroid Dread",
		"Donkey Kong Bananza (v3.2.0 & DLC).nup":                              "Donkey Kong Bananza",
		"The Legend of Zelda Ocarina of Time [0400486024dec000][v131072].nup": "The Legend of Zelda Ocarina of Time",
		"Just Dance 2022 Eur NSP - CLC.nsp":                                   "Just Dance 2022",
		"Cadence of Hyrule.nsp":                                               "Cadence of Hyrule",
		"The Legend of Zelda Echoes of Wisdom [01008CF01BAAC000][v0].nsp":     "The Legend of Zelda Echoes of Wisdom",
		"Super Mario 3D All-Stars V1.1.0 Eur SuperXCi - CLC.xci":              "Super Mario 3D All-Stars",
	} {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q, want %q", in, got, want)
		}
	}
	base := map[string]bool{
		"Zelda EoW [01008CF01BAAC000][v0].nsp":                                true,
		"Zelda EoW [01008CF01BAAC800][v65536].nsp":                            false,
		"Just Dance 2022 Update 326969.604112 Eur NSP - CLC.nsp":              false,
		"Just Dance 2023 [DLC][US].nsp":                                       false,
		"The Legend of Zelda Ocarina of Time [0400486024dec000][v131072].nup": true,
		"Metroid Dread.xci":                                                   true,
	}
	for in, want := range base {
		if got := IsBaseGame(in); got != want {
			t.Errorf("IsBaseGame(%q) = %v", in, got)
		}
	}
	if TitleID("x [0400486024DEC000][v1].nup") != "0400486024dec000" || TitleID("x.nsp") != "" {
		t.Error("TitleID")
	}
	if got := Slug("Pokémon Écarlate: Édition Spéciale!"); got != "pokemon-ecarlate-edition-speciale" {
		t.Errorf("Slug = %q", got)
	}
}

func touch(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func romTree(t *testing.T) (string, string) {
	dir := t.TempDir()
	sw, sw2 := filepath.Join(dir, "switch"), filepath.Join(dir, "switch2")
	touch(t, filepath.Join(sw, "Metroid Dread V2.1.0 Eur SuperXCi - CLC.xci"), 10)
	touch(t, filepath.Join(sw, "Zelda EoW", "Zelda EoW [01008CF01BAAC000][v0].nsp"), 5)
	touch(t, filepath.Join(sw, "Zelda EoW", "Zelda EoW [01008CF01BAAC800][v65536].nsp"), 5)
	touch(t, filepath.Join(sw, "Just Dance 2022 Update 1 Eur NSP - CLC.nsp"), 1)
	touch(t, filepath.Join(sw, ".hidden.nsp"), 1)
	touch(t, filepath.Join(sw, "metadata.txt"), 1)
	touch(t, filepath.Join(sw2, "Metroid Dread [0400aaaaaaaaa000][v0].nup"), 3)
	touch(t, filepath.Join(sw2, "Ocarina of Time [0400486024dec000][v131072].nup"), 3)
	return sw, sw2
}

func names(gs []provider.Game) []string {
	var out []string
	for _, g := range gs {
		out = append(out, g.ID+"="+g.Name)
	}
	return out
}

func TestScanProvider(t *testing.T) {
	sw, sw2 := romTree(t)
	def := Definition{
		ID: "emu", Name: "Emu", Executable: "/opt/emu dir/emu", Command: "{exe} -f -g {path} -w {width}",
		Categories: []string{"Emulated"},
		Scan: []ScanRoot{
			{Path: sw, Label: "Switch", Platform: "switch", Extensions: []string{".nsp", ".xci"}, SkipUpdates: Bool(true), CleanNames: Bool(true)},
			{Path: sw2, Label: "Switch 2", Platform: "switch2", Extensions: []string{".nup"}, SkipUpdates: Bool(true), CleanNames: Bool(true)},
		},
		Games: []Entry{
			{ID: "zelda-eow", Name: "The Legend of Zelda: Echoes of Wisdom", Tags: []string{"Favorites"}},
			{Name: "Celeste", Command: "celeste --fullscreen", Description: "Climb.\nMore."},
		},
		Hidden: []string{"ocarina-of-time"},
	}
	if err := def.Validate(nil); err != nil {
		t.Fatal(err)
	}
	p := New(def, Env{Log: quiet}, Hooks{})
	games, err := p.Games(context.Background(), provider.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"celeste=Celeste", "metroid-dread=Metroid Dread", "metroid-dread-switch-2=Metroid Dread",
		"zelda-eow=The Legend of Zelda: Echoes of Wisdom"}
	if got := names(games); !reflect.DeepEqual(got, want) {
		t.Fatalf("games %v, want %v", got, want)
	}
	byID := map[string]provider.Game{}
	for _, g := range games {
		byID[g.ID] = g
	}
	z := byID["zelda-eow"]
	if !z.Editable || z.Platform != "switch" || !reflect.DeepEqual(z.Categories, []string{"Emulated", "Switch"}) ||
		!reflect.DeepEqual(z.Tags, []string{"Favorites"}) || z.SizeOnDisk != 5 {
		t.Errorf("zelda %+v", z)
	}
	if z.Library != sw || z.LibraryLabel != "Switch" {
		t.Errorf("zelda library %q %q", z.Library, z.LibraryLabel)
	}
	if byID["metroid-dread-switch-2"].Platform != "switch2" || byID["metroid-dread"].Editable {
		t.Errorf("metroid %+v", byID["metroid-dread-switch-2"])
	}
	// Hidden games can still be fetched and launched.
	if _, err := p.Game(context.Background(), "ocarina-of-time"); err != nil {
		t.Error(err)
	}

	plan, err := p.LaunchPlan(context.Background(), "metroid-dread", provider.SunshineEnv{})
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"/opt/emu dir/emu", "-f", "-g", filepath.Join(sw, "Metroid Dread V2.1.0 Eur SuperXCi - CLC.xci")}
	if !reflect.DeepEqual(plan.Command, wantArgs) || plan.Watch.Kind != provider.WatchProcess {
		t.Errorf("plan %+v", plan)
	}
	plan, _ = p.LaunchPlan(context.Background(), "metroid-dread", provider.SunshineEnv{Width: 1920})
	if plan.Command[len(plan.Command)-1] != "1920" {
		t.Errorf("width not passed: %v", plan.Command)
	}
	plan, _ = p.LaunchPlan(context.Background(), "celeste", provider.SunshineEnv{})
	if !reflect.DeepEqual(plan.Command, []string{"celeste", "--fullscreen"}) {
		t.Errorf("celeste %v", plan.Command)
	}
	d, err := p.Details(context.Background(), "celeste", "en")
	if err != nil || d.ShortDescription != "Climb." || d.Source != "custom" {
		t.Errorf("details %+v %v", d, err)
	}
	if _, err := p.Game(context.Background(), "nope"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("err %v", err)
	}
}

func TestShellCommand(t *testing.T) {
	dir := t.TempDir()
	rom := filepath.Join(dir, "It's a game.iso")
	touch(t, rom, 1)
	def := Definition{ID: "sh", Name: "Sh", Shell: true, Command: "emu --rom {path} && echo {name}",
		Games: []Entry{{Name: "Game", Path: rom}}}
	p := New(def, Env{Log: quiet}, Hooks{})
	plan, err := p.LaunchPlan(context.Background(), "game", provider.SunshineEnv{})
	if err != nil {
		t.Fatal(err)
	}
	want := `emu --rom '` + strings.ReplaceAll(rom, "'", `'\''`) + `' && echo Game`
	if plan.Command[0] != "/bin/sh" || plan.Command[2] != want {
		t.Errorf("got %q, want %q", plan.Command, want)
	}
}

func TestValidate(t *testing.T) {
	bad := []Definition{
		{ID: "Bad ID", Name: "x"},
		{ID: "steam", Name: "x"},
		{ID: "x"},
		{ID: "x", Name: "x", Command: "{nope}"},
		{ID: "x", Name: "x", Scan: []ScanRoot{{Path: "relative", Extensions: []string{".iso"}}}},
		{ID: "x", Name: "x", Scan: []ScanRoot{{Path: "/a"}}},
		{ID: "x", Name: "x", Scan: []ScanRoot{{Path: "/a", Extensions: []string{"iso"}}}},
		{ID: "x", Name: "x", Scan: []ScanRoot{{Path: "/a", Extensions: []string{".iso"}, Exclude: "("}}},
		{ID: "x", Name: "x", Games: []Entry{{Name: "No command"}}},
		{ID: "x", Name: "x", Command: "a", Games: []Entry{{Name: "A"}, {Name: "a"}}},
		{ID: "x", Name: "x", Command: "a", Games: []Entry{{Name: "A", Artwork: provider.Artwork{Portrait: "cover.png"}}}},
		{ID: "x", Name: "x", Command: "a", Games: []Entry{{Name: "A", SteamGridDBID: -1}}},
	}
	for _, d := range bad {
		if err := d.Validate(func(id string) bool { return id == "steam" }); err == nil {
			t.Errorf("%+v: no error", d)
		}
	}
}

func newManager(t *testing.T) (*Manager, *provider.Registry) {
	t.Helper()
	reg, _ := provider.NewRegistry()
	m := &Manager{Dir: filepath.Join(t.TempDir(), "providers"), Registry: reg, Env: Env{Log: quiet},
		Reserved: func(id string) bool { return id == "steam" }}
	if err := m.Load(); err != nil {
		t.Fatal(err)
	}
	return m, reg
}

func TestManager(t *testing.T) {
	m, reg := newManager(t)
	if _, ok := reg.Get(ManualID); !ok {
		t.Fatal("manual provider not registered")
	}
	if v := m.List(); len(v) != 1 || v[0].Saved {
		t.Fatalf("list %+v", v)
	}
	e, err := m.PutGame(ManualID, "", Entry{Name: "Celeste", Command: "celeste"})
	if err != nil || e.ID != "celeste" {
		t.Fatalf("put %+v %v", e, err)
	}
	e2, _ := m.PutGame(ManualID, "", Entry{Name: "Celeste", Command: "celeste2"})
	if e2.ID != "celeste-2" {
		t.Errorf("second id %q", e2.ID)
	}
	if _, err := m.PutGame(ManualID, "celeste", Entry{Name: "Celeste DX", Command: "celeste", IGDBID: 7, SteamGridDBID: 42}); err != nil {
		t.Fatal(err)
	}
	games, _ := reg.Games(context.Background(), provider.Filter{}, provider.ListOptions{})
	if got := names(games); !reflect.DeepEqual(got, []string{"celeste-2=Celeste", "celeste=Celeste DX"}) {
		t.Errorf("games %v", got)
	}
	for _, g := range games {
		if g.ID == "celeste" && (g.IGDBID != 7 || g.SteamGridDBID != 42) {
			t.Errorf("ids not carried to the game: igdb %d steamgriddb %d", g.IGDBID, g.SteamGridDBID)
		}
	}
	if err := m.DeleteGame(ManualID, "celeste-2"); err != nil {
		t.Fatal(err)
	}

	sw, _ := romTree(t)
	def := Definition{ID: "emu", Name: "Emu", Command: "emu {path}",
		Scan: []ScanRoot{{Path: sw, Extensions: []string{".xci"}, CleanNames: Bool(true)}}}
	res, err := m.Preview(context.Background(), def)
	if err != nil || len(res.Games) != 1 || len(res.Commands["metroid-dread"]) != 2 {
		t.Fatalf("preview %+v %v", res, err)
	}
	if _, err := m.Put(def); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteGame("emu", "metroid-dread"); err != nil {
		t.Fatal(err)
	}
	if v, _ := m.Get("emu"); !reflect.DeepEqual(v.Definition.Hidden, []string{"metroid-dread"}) || v.Games != 0 {
		t.Errorf("hidden %+v", v)
	}
	if _, err := m.Put(Definition{ID: "steam", Name: "Nope"}); err == nil {
		t.Error("reserved id accepted")
	}
	if _, err := m.Put(Definition{ID: "x", Name: "X", Type: "nope"}); err == nil {
		t.Error("unknown type accepted")
	}

	// A new manager reads the saved files back.
	reg2, _ := provider.NewRegistry()
	m2 := &Manager{Dir: m.Dir, Registry: reg2, Env: Env{Log: quiet}}
	if err := m2.Load(); err != nil {
		t.Fatal(err)
	}
	if ids := reg2.IDs(); len(ids) != 2 {
		t.Errorf("ids %v", ids)
	}
	if err := m2.Delete("emu"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg2.Get("emu"); ok {
		t.Error("deleted provider still registered")
	}

	// A broken file is reported, not fatal.
	os.WriteFile(filepath.Join(m.Dir, "broken.json"), []byte("{"), 0o600)
	reg3, _ := provider.NewRegistry()
	m3 := &Manager{Dir: m.Dir, Registry: reg3, Env: Env{Log: quiet}}
	if err := m3.Load(); err != nil {
		t.Fatal(err)
	}
	if v, err := m3.Get("broken"); err != nil || v.Error == "" {
		t.Errorf("broken %+v %v", v, err)
	}
}

func TestShortcutArtwork(t *testing.T) {
	steam := t.TempDir()
	cfg := filepath.Join(steam, "userdata", "123", "config")
	rom := "/mnt/roms/switch/Metroid Dread.xci"
	sc := vdf.NewObject("0")
	sc.Add(vdf.NewValue("appid", "-1143257427")) // 3151709869 as int32
	sc.Add(vdf.NewValue("AppName", "Metroid Dread"))
	sc.Add(vdf.NewValue("Exe", `"/home/u/Applications/Lichii.AppImage"`))
	sc.Add(vdf.NewValue("LaunchOptions", `-f -g "`+rom+`"`))
	list := vdf.NewObject("shortcuts")
	list.Add(sc)
	root := vdf.NewObject("")
	root.Add(list)
	data := vdf.BinaryEncoder{}.Encode(nil, root)
	touch(t, filepath.Join(cfg, "shortcuts.vdf"), 0)
	os.WriteFile(filepath.Join(cfg, "shortcuts.vdf"), data, 0o644)
	touch(t, filepath.Join(cfg, "grid", "3151709869p.png"), 1)
	touch(t, filepath.Join(cfg, "grid", "3151709869_hero.jpg"), 1)

	list2 := ReadShortcuts(steam)
	if len(list2) != 1 || list2[0].AppID != 3151709869 {
		t.Fatalf("shortcuts %+v", list2)
	}
	x := &shortcutIndex{root: steam}
	a := x.artworkFor(rom)
	if !strings.HasSuffix(a.Portrait, "3151709869p.png") || !strings.HasSuffix(a.Hero, "3151709869_hero.jpg") || a.Logo != "" ||
		a.PortraitClean != "" { // Steam ROM Manager grids have the logo
		t.Errorf("artwork %+v", a)
	}
	if !x.artworkFor("/other.xci").Empty() {
		t.Error("artwork for an unknown file")
	}
}
