package steam

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/prompt"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/steam/steamtest"
	"github.com/NicolasGuilloux/sunlight/internal/sysinfo"
	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

const gib = int64(1) << 30

// appInfoWithDepots encodes an appinfo.vdf (v28) with one app and depots.
func appInfoWithDepots(appid uint32, name, installdir string, depots map[string]map[string]string) []byte {
	root := vdf.NewObject("")
	ai := root.Add(vdf.NewObject("appinfo"))
	c := ai.Add(vdf.NewObject("common"))
	c.Add(vdf.NewValue("name", name))
	c.Add(vdf.NewValue("type", "Game"))
	ai.Add(vdf.NewObject("config")).Add(vdf.NewValue("installdir", installdir))
	ds := ai.Add(vdf.NewObject("depots"))
	ds.Add(vdf.NewObject("branches")).Add(vdf.NewObject("public")).Add(vdf.NewValue("buildid", "1"))
	for id, f := range depots {
		d := ds.Add(vdf.NewObject(id))
		cfg := d.Add(vdf.NewObject("config"))
		for k, v := range f {
			switch k {
			case "oslist", "language", "lowviolence":
				cfg.Add(vdf.NewValue(k, v))
			case "size":
				d.Add(vdf.NewObject("manifests")).Add(vdf.NewObject("public")).Add(vdf.NewValue("size", v))
			default:
				d.Add(vdf.NewValue(k, v))
			}
		}
	}
	kv := vdf.BinaryEncoder{}.Encode(nil, root)
	buf := binary.LittleEndian.AppendUint32(nil, appInfoV28)
	buf = binary.LittleEndian.AppendUint32(buf, 1)
	buf = binary.LittleEndian.AppendUint32(buf, appid)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(60+len(kv)))
	buf = append(buf, make([]byte, 60)...)
	buf = append(buf, kv...)
	return binary.LittleEndian.AppendUint32(buf, 0)
}

type libEnv struct {
	s        *Provider
	l        *fakeLauncher
	restarts atomic.Int32
	failNext atomic.Bool
	running  atomic.Uint32                 // app id of the running Steam game
	gate     atomic.Pointer[chan struct{}] // the next restart waits for it to close
	in       steamtest.Install
	prompts  *prompt.Manager
	evs      <-chan events.Event
}

// newLibEnv: a Steam root (500 GiB free) and a second library "Games"
// (5 GiB free), Portal 2 (620, 13 GiB for Windows) known to appinfo and
// not installed.
func newLibEnv(t *testing.T, mode string) *libEnv {
	t.Helper()
	in := steamtest.New(t, nil, nil)
	in.Root, _ = filepath.EvalSymlinks(in.Root)
	in.Extra, _ = filepath.EvalSymlinks(in.Extra)
	// libraryfolders.vdf with the resolved paths.
	os.WriteFile(filepath.Join(in.Root, "steamapps", "libraryfolders.vdf"), []byte(`"libraryfolders"
{
	"0"
	{
		"path"		"`+escapeVDF(in.Root)+`"
		"label"		""
	}
	"1"
	{
		"path"		"`+escapeVDF(in.Extra)+`"
		"label"		"Games"
	}
}
`), 0o644)
	copyFile(t, "testdata/loginusers.vdf", filepath.Join(in.Root, "config", "loginusers.vdf"))
	os.MkdirAll(filepath.Join(in.Root, "appcache"), 0o755)
	os.WriteFile(filepath.Join(in.Root, "appcache", "appinfo.vdf"), appInfoWithDepots(620, "Portal 2", "Portal 2", map[string]map[string]string{
		"621": {"size": "13958643712"},                                  // 13 GiB, every OS
		"623": {"oslist": "windows", "language": "french", "size": "1"}, // language-specific
		"624": {"dlcappid": "700", "size": "99"},                        // DLC
		"625": {"depotfromapp": "228980"},                               // shared redistributable
	}), 0o644)

	free := map[string]int64{normalizePath(in.Root): 500 * gib, normalizePath(in.Extra): 5 * gib}
	orig := diskUsage
	diskUsage = func(p string) (sysinfo.DiskUsage, error) {
		return sysinfo.DiskUsage{TotalBytes: 1000 * gib, FreeBytes: free[normalizePath(p)], ID: p}, nil
	}
	t.Cleanup(func() { diskUsage = orig })

	b := events.NewBroker()
	evs, stop := b.Subscribe(64)
	t.Cleanup(stop)
	l := &fakeLauncher{}
	s, err := New(Config{Root: in.Root, Launcher: l, Events: b, Language: "fr", LibraryInstall: mode,
		RestartDelay: time.Millisecond, RestartPoll: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	pm := prompt.NewManager(b, "fr", nil)
	s.SetPrompter(pm)
	e := &libEnv{s: s, l: l, in: in, prompts: pm, evs: evs}
	s.restart = func(_ context.Context, down func()) error {
		e.restarts.Add(1)
		if g := e.gate.Swap(nil); g != nil {
			<-*g // held by the test
		}
		if e.failNext.Swap(false) {
			return errors.New("restart failed")
		}
		if down != nil {
			down()
		}
		return nil
	}
	s.gameRunning = func(string) uint32 { return e.running.Load() }
	return e
}

// waitRestarts waits until the client was restarted n times.
func (e *libEnv) waitRestarts(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < 200 && int(e.restarts.Load()) < n; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // no extra restart
	if got := int(e.restarts.Load()); got != n {
		t.Fatalf("%d client restarts, want %d", got, n)
	}
}

// event waits for an event of type typ, skipping others.
func (e *libEnv) event(t *testing.T, typ string) events.Event {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case ev := <-e.evs:
			if ev.Type == typ {
				return ev
			}
		case <-timeout:
			t.Fatalf("no %s event", typ)
		}
	}
}

func (e *libEnv) noEvent(t *testing.T, typ string) {
	t.Helper()
	timeout := time.After(100 * time.Millisecond)
	for {
		select {
		case ev := <-e.evs:
			if ev.Type == typ {
				t.Errorf("unexpected %s: %+v", typ, ev)
			}
		case <-timeout:
			return
		}
	}
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s not written", path)
}

func (f *fakeLauncher) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.uris...)
}

func TestLibraryPromptFlow(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	ctx := context.Background()
	d, err := e.s.Install(ctx, "620")
	if err != nil {
		t.Fatal(err)
	}
	if d.State != provider.StateRequested || d.PromptID == "" || d.Name != "Portal 2" {
		t.Fatalf("download %+v", d)
	}
	if ev := e.event(t, events.InstallRequested); ev.Data.(provider.Download).PromptID != d.PromptID {
		t.Errorf("install.requested %+v", ev)
	}
	if len(e.l.sent()) != 0 || e.restarts.Load() != 0 {
		t.Errorf("steam called before the answer: %v, %d restarts", e.l.sent(), e.restarts.Load())
	}
	// Idempotent while the prompt is open.
	if d2, _ := e.s.Install(ctx, "620"); d2.PromptID != d.PromptID {
		t.Errorf("second install %+v", d2)
	}
	if dl := e.s.Downloads(); len(dl) != 1 || dl[0].PromptID != d.PromptID || dl[0].State != provider.StateRequested {
		t.Errorf("downloads %+v", dl)
	}

	ps := e.prompts.List()
	if len(ps) != 1 {
		t.Fatalf("prompts %+v", ps)
	}
	p := ps[0]
	if p.ID != d.PromptID || p.Provider != "steam" || p.GameID != "620" || p.GameName != "Portal 2" || p.Kind != prompt.KindChoice ||
		p.Title != "Où installer Portal 2 ?" || p.Message != "Taille estimée : 13 Go." {
		t.Errorf("prompt %+v", p)
	}
	if len(p.Options) != 2 {
		t.Fatalf("options %+v", p.Options)
	}
	home, games := p.Options[0], p.Options[1]
	if home.ID != e.in.Root || home.Label != e.in.Root || home.Detail != "500 Go libres" || !home.Recommended || home.Disabled {
		t.Errorf("root option %+v", home)
	}
	if games.ID != e.in.Extra || games.Label != "Games ("+e.in.Extra+")" || games.Detail != "5 Go libres" || games.Recommended ||
		!games.Disabled || games.DisabledReason != "Espace insuffisant : 13 Go nécessaires" {
		t.Errorf("games option %+v", games)
	}
	if _, err := e.prompts.Answer(p.ID, e.in.Extra, "test"); !errors.Is(err, prompt.ErrInvalidOption) {
		t.Errorf("answer with the full library: %v", err)
	}

	// The answer writes the stub manifest in the chosen library, then
	// restarts the client (no steam://install: it would open the dialog).
	if _, err := e.prompts.Answer(p.ID, e.in.Root, "test"); err != nil {
		t.Fatal(err)
	}
	stub := ManifestPath(e.in.Root, 620)
	waitFile(t, stub)
	e.waitRestarts(t, 1)
	if got := e.l.sent(); len(got) != 0 {
		t.Errorf("uris %v", got)
	}
	m, err := ReadAppManifest(stub)
	if err != nil || m.AppID != 620 || m.StateFlags != 1026 || m.InstallDir != "Portal 2" || m.Name != "Portal 2" {
		t.Errorf("stub %+v %v", m, err)
	}
	raw, _ := os.ReadFile(stub)
	if !strings.Contains(string(raw), `"LastOwner"		"76561197960287930"`) {
		t.Errorf("stub content:\n%s", raw)
	}
	e.noEvent(t, events.InstallCancelled)

	// Until the client rewrites the stub, the install stays requested.
	e.s.tracker.Scan()
	if dl := e.s.Downloads(); len(dl) != 1 || dl[0].State != provider.StateRequested || dl[0].PromptID != "" {
		t.Errorf("downloads with the stub %+v", dl)
	}
	// The client takes it over: downloading.
	e.in.WriteManifest(t, e.in.Root, 620, "Portal 2", int(FlagUpdateRequired|FlagUpdateStarted|FlagDownloading), 100, 10)
	future := time.Now().Add(2 * time.Second)
	os.Chtimes(stub, future, future)
	e.s.tracker.Scan()
	if dl := e.s.Downloads(); len(dl) != 1 || dl[0].State != provider.StateDownloading {
		t.Errorf("downloads after the client took over %+v", dl)
	}
	if _, ok := e.s.tracker.Pending(620); ok {
		t.Error("request still pending after the client took over")
	}
}

func TestLibraryPromptCancelAndExpiry(t *testing.T) {
	ctx := context.Background()

	// Cancel from a client (POST /v1/prompts/{id}/cancel).
	e := newLibEnv(t, LibraryInstallManifest)
	d, _ := e.s.Install(ctx, "620")
	e.prompts.Cancel(d.PromptID, "iPhone")
	if ev := e.event(t, events.InstallCancelled); ev.Data.(events.GameRef).ID != "620" {
		t.Errorf("install.cancelled %+v", ev)
	}
	if _, ok := e.s.tracker.Pending(620); ok || len(e.s.Downloads()) != 0 {
		t.Errorf("request kept after cancel")
	}

	// Cancel of the install (POST .../cancel on the game) closes the prompt.
	d, _ = e.s.Install(ctx, "620")
	if got, err := e.s.Cancel(ctx, "620"); err != nil || got.State != provider.StateNotInstalled {
		t.Fatalf("cancel: %+v %v", got, err)
	}
	e.event(t, events.InstallCancelled)
	if p, _ := e.prompts.Get(d.PromptID); p.State != prompt.StateCancelled {
		t.Errorf("prompt after install cancel: %+v", p)
	}
	e.noEvent(t, events.InstallCancelled) // only once

	// Expiry aborts like a cancel.
	e.prompts.TTL = 30 * time.Millisecond
	d, _ = e.s.Install(ctx, "620")
	e.event(t, events.InstallCancelled)
	if p, _ := e.prompts.Get(d.PromptID); p.State != prompt.StateExpired {
		t.Errorf("prompt %+v", p)
	}
	if len(e.l.sent()) != 0 || e.restarts.Load() != 0 {
		t.Errorf("steam called: %v, %d restarts", e.l.sent(), e.restarts.Load())
	}
	if _, err := os.Stat(ManifestPath(e.in.Root, 620)); err == nil {
		t.Error("stub written")
	}
}

func TestInstallToChosenLibrary(t *testing.T) {
	ctx := context.Background()
	e := newLibEnv(t, LibraryInstallManifest)
	if !provider.CapabilitiesOf(e.s).InstallLibrary {
		t.Error("install_library false with the manifest mode")
	}
	if _, err := e.s.InstallTo(ctx, "620", "/nope"); !errors.Is(err, provider.ErrUnknownLibrary) {
		t.Errorf("unknown library: %v", err)
	}
	d, err := e.s.InstallTo(ctx, "620", e.in.Extra)
	if err != nil || d.State != provider.StateRequested || d.PromptID != "" {
		t.Fatalf("install to: %+v %v", d, err)
	}
	e.event(t, events.InstallRequested)
	if _, err := os.Stat(ManifestPath(e.in.Extra, 620)); err != nil {
		t.Errorf("stub not in the chosen library: %v", err)
	}
	e.waitRestarts(t, 1)
	if got := e.l.sent(); len(got) != 0 {
		t.Errorf("uris %v", got)
	}
	if len(e.prompts.List()) != 0 {
		t.Error("prompt opened")
	}
	// Cancelling before the client reacts removes the stub.
	e.s.tracker.Scan()
	if _, err := e.s.Cancel(ctx, "620"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ManifestPath(e.in.Extra, 620)); err == nil {
		t.Error("stub kept after cancel")
	}
	e.event(t, events.InstallCancelled)
	e.s.tracker.Scan()
	e.noEvent(t, events.UninstallFinished)
	if len(e.s.Downloads()) != 0 {
		t.Errorf("downloads %+v", e.s.Downloads())
	}

	// {"library"} while the prompt is open answers it.
	d, _ = e.s.Install(ctx, "620")
	if _, err := e.s.InstallTo(ctx, "620", e.in.Root); err != nil {
		t.Fatal(err)
	}
	if p, _ := e.prompts.Get(d.PromptID); p.State != prompt.StateAnswered || p.Answer != e.in.Root {
		t.Errorf("prompt %+v", p)
	}
	waitFile(t, ManifestPath(e.in.Root, 620))
	e.waitRestarts(t, 2)
}

func TestLibraryInstallOff(t *testing.T) {
	ctx := context.Background()
	e := newLibEnv(t, "")
	if provider.CapabilitiesOf(e.s).InstallLibrary {
		t.Error("install_library true without a mode")
	}
	if _, err := e.s.InstallTo(ctx, "620", e.in.Root); !errors.Is(err, provider.ErrNotSupported) {
		t.Errorf("install to: %v", err)
	}
	d, err := e.s.Install(ctx, "620")
	if err != nil || d.PromptID != "" || len(e.prompts.List()) != 0 {
		t.Fatalf("install: %+v %v", d, err)
	}
	if got := e.l.sent(); len(got) != 1 || got[0] != "steam://install/620" {
		t.Errorf("uris %v", got)
	}
	if _, err := New(Config{Root: e.in.Root, Launcher: e.l, LibraryInstall: "magic"}); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestSingleLibraryNoPrompt(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	os.WriteFile(filepath.Join(e.in.Root, "steamapps", "libraryfolders.vdf"), []byte(`"libraryfolders"
{
	"0"
	{
		"path"		"`+escapeVDF(e.in.Root)+`"
		"label"		""
	}
}
`), 0o644)
	e.s.tracker.Scan()
	d, err := e.s.Install(context.Background(), "620")
	if err != nil || d.PromptID != "" || len(e.prompts.List()) != 0 {
		t.Fatalf("install: %+v %v", d, err)
	}
	if _, err := os.Stat(ManifestPath(e.in.Root, 620)); err != nil {
		t.Errorf("stub: %v", err)
	}
}

func TestRecommendedIsSteamDefault(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	// The client's last install folder is "Games" (index 1), and it fits.
	cfgDir := filepath.Join(e.in.Root, "userdata", "22202", "config")
	os.MkdirAll(cfgDir, 0o755)
	os.WriteFile(filepath.Join(cfgDir, "localconfig.vdf"), []byte("\"UserLocalConfigStore\"\n{\n\t\"LastInstallFolderIndex\"\t\t\"1\"\n}\n"), 0o644)
	libs, _ := e.s.Libraries(context.Background())
	p := e.s.libraryPrompt(620, "Portal 2", libs, 1*gib)
	if !p.Options[1].Recommended || p.Options[0].Recommended {
		t.Errorf("options %+v", p.Options)
	}
	// It does not fit: the enabled library with the most space.
	p = e.s.libraryPrompt(620, "Portal 2", libs, 13*gib)
	if !p.Options[0].Recommended || p.Options[1].Recommended {
		t.Errorf("options %+v", p.Options)
	}
	// Unknown size: nothing disabled, no message.
	p = e.s.libraryPrompt(620, "Portal 2", libs, 0)
	if p.Message != "" || p.Options[0].Disabled || p.Options[1].Disabled {
		t.Errorf("unknown size %+v", p)
	}
	// English.
	e.s.cfg.Language = "en"
	p = e.s.libraryPrompt(620, "Portal 2", libs, 13*gib)
	if p.Title != "Where to install Portal 2?" || p.Options[0].Detail != "500 GB free" || p.Options[1].DisabledReason != "Not enough space: 13 GB needed" {
		t.Errorf("english %+v", p)
	}
}

func TestStubExpires(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	e.s.tracker.RequestTTL = 50 * time.Millisecond
	if _, err := e.s.InstallTo(context.Background(), "620", e.in.Root); err != nil {
		t.Fatal(err)
	}
	e.s.tracker.Scan()
	time.Sleep(60 * time.Millisecond)
	e.s.tracker.Scan()
	e.event(t, events.InstallExpired)
	if _, err := os.Stat(ManifestPath(e.in.Root, 620)); err == nil {
		t.Error("untouched stub kept after expiry")
	}
	e.s.tracker.Scan()
	e.noEvent(t, events.UninstallFinished)
}

func TestWriteStubManifest(t *testing.T) {
	lib := t.TempDir()
	if _, err := WriteStubManifest(lib, 1, "x", "", ""); err == nil {
		t.Error("library without steamapps accepted")
	}
	os.MkdirAll(filepath.Join(lib, "steamapps"), 0o755)
	p, err := WriteStubManifest(lib, 2, `Half-Life: Alyx?`, "", "")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := ReadAppManifest(p)
	if m.InstallDir != "Half-Life Alyx" {
		t.Errorf("installdir %q", m.InstallDir)
	}
	if raw, _ := os.ReadFile(p); strings.Contains(string(raw), "LastOwner") {
		t.Error("empty LastOwner written")
	}
	if _, err := WriteStubManifest(lib, 2, "y", "y", ""); !errors.Is(err, provider.ErrBusy) {
		t.Errorf("overwrite: %v", err)
	}
	if _, err := WriteStubManifest(lib, 3, "", "../evil", ""); err == nil {
		t.Error("installdir with a separator accepted")
	}
}

func TestInstallSizeAndFormat(t *testing.T) {
	infos, err := ParseAppInfo(appInfoWithDepots(1, "G", "G", map[string]map[string]string{
		"2": {"oslist": "windows", "size": "100"},
		"3": {"oslist": "linux", "size": "40"},
		"4": {"size": "5"}, // every OS
		"5": {"oslist": "windows", "size": "7", "lowviolence": "1"},
		"6": {"maxsize": "3", "oslist": "macos"},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := infos[1]
	if a.InstallDir != "G" || len(a.Depots) != 4 {
		t.Fatalf("app %+v", a)
	}
	if a.InstallSize("linux") != 45 || a.InstallSize("windows") != 105 || a.InstallSize("darwin") != 8 {
		t.Errorf("sizes linux %d windows %d darwin %d", a.InstallSize("linux"), a.InstallSize("windows"), a.InstallSize("darwin"))
	}
	noLinux := AppInfo{Depots: []Depot{{OSList: []string{"windows"}, Size: 9}}}
	if noLinux.InstallSize("linux") != 9 { // Proton
		t.Errorf("proton size %d", noLinux.InstallSize("linux"))
	}
	for n, want := range map[int64]string{512: "512 o", 1536: "1,5 Ko", 412 * gib: "412 Go", 3 * gib / 2: "1,5 Go", 2 * 1024 * gib: "2 To"} {
		if got := formatBytes(n, true); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", n, got, want)
		}
	}
	if got := formatBytes(412*gib, false); got != "412 GB" {
		t.Errorf("english %q", got)
	}
}

func escapeVDF(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }

// When the client installs elsewhere (its dialog opened after all and the
// user picked another library), its manifest wins and the stub goes.
func TestStubLeftoverWhenInstalledElsewhere(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	if _, err := e.s.InstallTo(context.Background(), "620", e.in.Root); err != nil {
		t.Fatal(err)
	}
	e.s.tracker.Scan()
	time.Sleep(20 * time.Millisecond)
	e.in.WriteManifest(t, e.in.Extra, 620, "Portal 2", int(FlagUpdateRequired|FlagUpdateStarted|FlagDownloading), 100, 10)
	future := time.Now().Add(2 * time.Second)
	os.Chtimes(ManifestPath(e.in.Extra, 620), future, future)
	e.s.tracker.Scan()
	if dl := e.s.Downloads(); len(dl) != 1 || dl[0].State != provider.StateDownloading {
		t.Errorf("downloads %+v", dl)
	}
	if _, err := os.Stat(ManifestPath(e.in.Root, 620)); err == nil {
		t.Error("leftover stub kept")
	}
	if _, ok := e.s.tracker.Pending(620); ok {
		t.Error("request still pending")
	}
	e.s.tracker.Scan()
	e.noEvent(t, events.UninstallFinished)
	if a := e.s.tracker.Apps()[620]; a.Manifest.Library != e.in.Extra {
		t.Errorf("app library %q", a.Manifest.Library)
	}
}
