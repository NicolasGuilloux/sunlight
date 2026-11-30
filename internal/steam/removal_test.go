package steam

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// installedApp writes an app with its folders in library: the manifest, the
// install folder, a shader cache, a workshop manifest and a Proton prefix.
func installedApp(t *testing.T, e *libEnv, library string, appid int, name string, flags StateFlags) {
	t.Helper()
	e.in.WriteManifest(t, library, appid, name, int(flags), 100, 40)
	sa := filepath.Join(library, "steamapps")
	for _, d := range []string{"common/" + name, "shadercache/" + itoa(appid), "downloading/" + itoa(appid), "compatdata/" + itoa(appid) + "/pfx"} {
		os.MkdirAll(filepath.Join(sa, d), 0o755)
		os.WriteFile(filepath.Join(sa, d, "file"), []byte("x"), 0o644)
	}
	os.MkdirAll(filepath.Join(sa, "workshop"), 0o755)
	os.WriteFile(filepath.Join(sa, "workshop", "appworkshop_"+itoa(appid)+".acf"), []byte("x"), 0o644)
	if err := e.s.tracker.Scan(); err != nil {
		t.Fatal(err)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// waitGone waits for the background deletion of path.
func waitGone(t *testing.T, path string) {
	t.Helper()
	for i := 0; i < 200 && exists(path); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if exists(path) {
		t.Errorf("%s still there", path)
	}
}

// An uninstall in the restart mode never opens Steam's dialog: it waits
// for a moment without game or stream, then removes the game while the
// client is down. The Proton prefix (saves) stays.
func TestUninstallRestartRemovesTheGame(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	installedApp(t, e, e.in.Extra, 1030300, "Hollow Knight Silksong", FlagFullyInstalled)
	busy := make(chan i18n.Text, 1)
	busy <- i18n.New(i18n.BusyStreaming)
	e.s.SetBusy(func() i18n.Text {
		select {
		case r := <-busy:
			busy <- r
			return r
		default:
			return i18n.Text{}
		}
	})
	ctx := context.Background()
	if err := e.s.Uninstall(ctx, "1030300"); err != nil {
		t.Fatal(err)
	}
	e.event(t, events.UninstallRequested)
	if len(e.l.uris) != 0 {
		t.Fatalf("uris %v: steam://uninstall opens a dialog", e.l.uris)
	}
	waitHint(t, e.s, "a Moonlight client is streaming from Sunshine")
	dl := e.s.Downloads()
	if dl[0].State != provider.StateUninstalling || dl[0].HintCode != i18n.SteamRemoveWaiting {
		t.Errorf("download %+v", dl[0])
	}
	// A French client gets the hint, and the reason in it, in French.
	if fr := dl[0].Localized("fr").Hint; fr != "Steam redémarrera pour supprimer le jeu, sans fenêtre de confirmation, dès qu'aucun jeu ni stream ne sera en cours (un client Moonlight est en stream sur Sunshine)." {
		t.Errorf("french hint %q", fr)
	}
	if err := e.s.Uninstall(ctx, "1030300"); err != nil { // again: nothing more
		t.Fatal(err)
	}
	if _, err := e.s.Install(ctx, "1030300"); !errors.Is(err, provider.ErrAlreadyInstalled) && !errors.Is(err, provider.ErrBusy) {
		t.Errorf("install while removing: %v", err)
	}
	if e.restarts.Load() != 0 || !exists(ManifestPath(e.in.Extra, 1030300)) {
		t.Fatal("removed during the stream")
	}

	<-busy // the stream ends
	e.waitRestarts(t, 1)
	sa := filepath.Join(e.in.Extra, "steamapps")
	if exists(ManifestPath(e.in.Extra, 1030300)) {
		t.Fatal("manifest kept")
	}
	ev := e.event(t, events.UninstallFinished)
	if ev.Data.(events.GameRef).ID != "1030300" {
		t.Errorf("event %+v", ev)
	}
	for _, d := range []string{"common/Hollow Knight Silksong", "shadercache/1030300", "downloading/1030300", "workshop/appworkshop_1030300.acf"} {
		waitGone(t, filepath.Join(sa, d))
	}
	if !exists(filepath.Join(sa, "compatdata", "1030300", "pfx", "file")) {
		t.Error("the Proton prefix (saves) was removed")
	}
	matches, _ := filepath.Glob(filepath.Join(sa, trashPrefix+"*"))
	for i := 0; i < 200 && len(matches) > 0; i++ {
		time.Sleep(5 * time.Millisecond)
		matches, _ = filepath.Glob(filepath.Join(sa, trashPrefix+"*"))
	}
	if len(matches) > 0 {
		t.Errorf("trash left: %v", matches)
	}
	if len(e.s.Downloads()) != 0 {
		t.Errorf("downloads %+v", e.s.Downloads())
	}
}

// Cancelling a download in the restart mode removes the partial download
// the same way and says install.cancelled.
func TestCancelRestartRemovesThePartialDownload(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	installedApp(t, e, e.in.Extra, 1903340, "Expedition 33", FlagUpdateRequired|FlagUpdateStarted)
	d, err := e.s.Cancel(context.Background(), "1903340")
	if err != nil || d.State != provider.StateUninstalling {
		t.Fatalf("cancel: %+v %v", d, err)
	}
	e.waitRestarts(t, 1)
	e.event(t, events.InstallCancelled)
	e.noEvent(t, events.UninstallFinished)
	waitGone(t, filepath.Join(e.in.Extra, "steamapps", "common", "Expedition 33"))
	if len(e.l.uris) != 0 {
		t.Errorf("uris %v", e.l.uris)
	}
}

// An install folder another app of the library uses stays; a client that
// does not restart removes nothing.
func TestUninstallRestartKeepsSharedFolderAndFailedRestart(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	installedApp(t, e, e.in.Root, 400, "Portal", FlagFullyInstalled)
	e.in.WriteManifest(t, e.in.Root, 401, "Portal", int(FlagFullyInstalled), 0, 0) // same installdir
	e.s.tracker.Scan()
	if err := e.s.Uninstall(context.Background(), "400"); err != nil {
		t.Fatal(err)
	}
	e.waitRestarts(t, 1)
	if exists(ManifestPath(e.in.Root, 400)) || !exists(filepath.Join(e.in.Root, "steamapps", "common", "Portal", "file")) {
		t.Error("want the manifest removed and the shared folder kept")
	}

	e.failNext.Store(true)
	if err := e.s.Uninstall(context.Background(), "401"); err != nil {
		t.Fatal(err)
	}
	e.waitRestarts(t, 2)
	if !exists(ManifestPath(e.in.Root, 401)) {
		t.Error("removed although the client did not restart")
	}
	for i := 0; i < 200 && len(e.s.Downloads()) > 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if len(e.s.Downloads()) != 0 {
		t.Errorf("request kept after a failed restart: %+v", e.s.Downloads())
	}
}

func TestUninstallMode(t *testing.T) {
	for _, c := range []struct {
		mode, lib, cmd string
		want           bool
	}{
		{"", LibraryInstallManifest, "", true},
		{"", LibraryInstallManifest, "my-restart", false},
		{"", LibraryInstallOff, "", false},
		{UninstallDialog, LibraryInstallManifest, "", false},
		{UninstallRestart, LibraryInstallOff, "", true},
	} {
		s := &Provider{cfg: Config{Uninstall: c.mode, LibraryInstall: c.lib, RestartCmd: c.cmd}}
		if got := s.removesFiles(); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
	if ValidUninstall("files") == nil || ValidUninstall("auto") != nil {
		t.Error("ValidUninstall")
	}
	if !validInstallDir("Portal 2") || validInstallDir("..") || validInstallDir("a/b") || validInstallDir("") {
		t.Error("validInstallDir")
	}
}
