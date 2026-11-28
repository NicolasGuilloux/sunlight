package steam

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/steam/steamtest"
)

type fakeLauncher struct {
	mu   sync.Mutex
	uris []string
	err  error
}

func (f *fakeLauncher) Name() string { return "fake" }
func (f *fakeLauncher) Open(_ context.Context, uri string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.uris = append(f.uris, uri)
	return nil
}

func ownedServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"response":{"game_count":3,"games":[
			{"appid":570,"name":"Dota 2","playtime_forever":5321,"rtime_last_played":1732600000},
			{"appid":620,"name":"Portal 2","playtime_forever":610},
			{"appid":1145360,"name":"Hades","playtime_forever":0}]}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestProvider(t *testing.T, withAPI bool) (*Provider, *fakeLauncher, steamtest.Install) {
	in := steamtest.New(t, []string{"570", "228980", "1493710"}, []string{"1145360"})
	in.Root, _ = filepath.EvalSymlinks(in.Root) // FindRoot resolves symlinks (/var -> /private/var on macOS)
	copyFile(t, "testdata/loginusers.vdf", filepath.Join(in.Root, "config", "loginusers.vdf"))
	l := &fakeLauncher{}
	cfg := Config{Root: in.Root, Launcher: l, Events: events.NewBroker()}
	if withAPI {
		cfg.WebAPIKey = "KEY"
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if withAPI {
		s.owned.(*WebAPI).BaseURL = ownedServer(t).URL
	}
	return s, l, in
}

func TestStoreGamesWithWebAPI(t *testing.T) {
	s, _, in := newTestProvider(t, true)
	games, err := s.Games(context.Background(), provider.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, g := range games {
		got = append(got, g.ID+":"+string(g.State))
	}
	// Tools (228980, 1493710) are hidden; Portal 2 is owned but not installed.
	if strings.Join(got, ",") != "570:installed,1145360:queued,620:not_installed" {
		t.Fatalf("games = %v", got)
	}
	dota := games[0]
	if !dota.Installed || !dota.Owned || dota.PlaytimeMinutes != 5321 || dota.SizeOnDisk != 39811234567 ||
		dota.InstallDir != filepath.Join(in.Root, "steamapps", "common", "dota 2 beta") ||
		!strings.HasSuffix(dota.Artwork.Portrait, "/570/library_600x900.jpg") {
		t.Errorf("dota = %+v", dota)
	}
	if hades := games[1]; hades.Progress == nil || hades.Progress.Percent != 50 || hades.Library != in.Extra {
		t.Errorf("hades = %+v", hades)
	}
	st := s.Status(context.Background()).(Status)
	if st.OwnedSource != "web_api" || st.OwnedCount != 3 || st.User != "Gabe" {
		t.Errorf("status = %+v", st)
	}
}

func TestStoreGamesLocalFallback(t *testing.T) {
	s, _, _ := newTestProvider(t, false)
	games, err := s.Games(context.Background(), provider.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(games) != 2 || games[0].Name != "Dota 2" || games[1].Name != "Hades" || !games[0].Owned {
		t.Errorf("games = %+v", games)
	}
	if st := s.Status(context.Background()).(Status); st.OwnedSource != "local" {
		t.Errorf("status = %+v", st)
	}
}

func TestStoreWebAPIFailureFallsBack(t *testing.T) {
	s, _, _ := newTestProvider(t, true)
	s.owned.(*WebAPI).BaseURL = "http://127.0.0.1:1" // nothing listens
	games, _ := s.Games(context.Background(), provider.ListOptions{})
	if len(games) != 2 {
		t.Errorf("games = %+v", games)
	}
	st := s.Status(context.Background()).(Status)
	if st.OwnedSource != "local" || st.OwnedError == "" || strings.Contains(st.OwnedError, "KEY") {
		t.Errorf("status = %+v", st)
	}
}

func TestStoreInstall(t *testing.T) {
	s, l, _ := newTestProvider(t, true)
	ctx := context.Background()

	if _, err := s.Install(ctx, "570"); !errors.Is(err, provider.ErrAlreadyInstalled) {
		t.Errorf("installed game: %v", err)
	}
	if _, err := s.Install(ctx, "abc"); !errors.Is(err, provider.ErrInvalidID) {
		t.Errorf("bad id: %v", err)
	}
	d, err := s.Install(ctx, "1145360") // already queued: returns current state
	if err != nil || d.State != provider.StateQueued {
		t.Errorf("queued game: %+v %v", d, err)
	}
	d, err = s.Install(ctx, "620")
	if err != nil || d.State != provider.StateRequested || d.Name != "Portal 2" {
		t.Fatalf("install: %+v %v", d, err)
	}
	if _, err := s.Install(ctx, "620"); err != nil {
		t.Fatal(err)
	}
	if len(l.uris) != 1 || l.uris[0] != "steam://install/620" {
		t.Errorf("uris = %v", l.uris)
	}
	g, err := s.Game(ctx, "620")
	if err != nil || g.State != provider.StateRequested {
		t.Errorf("game = %+v %v", g, err)
	}
	if _, err := s.Game(ctx, "999"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing game: %v", err)
	}

	l.err = ErrNoLauncher
	if _, err := s.Install(ctx, "999"); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("no launcher: %v", err)
	}
}

func TestStoreUninstall(t *testing.T) {
	s, l, _ := newTestProvider(t, true)
	ctx := context.Background()
	if err := s.Uninstall(ctx, "620"); !errors.Is(err, provider.ErrNotInstalled) {
		t.Errorf("not installed: %v", err)
	}
	if err := s.Uninstall(ctx, "570"); err != nil {
		t.Fatal(err)
	}
	if l.uris[0] != "steam://uninstall/570" {
		t.Errorf("uris = %v", l.uris)
	}
	g, _ := s.Game(ctx, "570")
	if g.State != provider.StateUninstalling {
		t.Errorf("state = %s", g.State)
	}
}

func TestStoreLibraries(t *testing.T) {
	s, _, in := newTestProvider(t, false)
	libs, err := s.Libraries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(libs) != 2 || libs[0].Path != in.Root || libs[0].Games != 3 || libs[1].Games != 1 || libs[0].FreeBytes <= 0 {
		t.Errorf("libs = %+v", libs)
	}
}

func TestStoreCancel(t *testing.T) {
	s, l, in := newTestProvider(t, true)
	ctx := context.Background()
	evs, stop := s.cfg.Events.Subscribe(50)
	defer stop()

	if _, err := s.Cancel(ctx, "570"); !errors.Is(err, provider.ErrNotDownloading) {
		t.Errorf("installed game: %v", err)
	}
	if _, err := s.Cancel(ctx, "620"); !errors.Is(err, provider.ErrNotDownloading) {
		t.Errorf("not installed: %v", err)
	}

	// A request Steam has not picked up is dropped, no URI sent.
	if _, err := s.Install(ctx, "620"); err != nil {
		t.Fatal(err)
	}
	d, err := s.Cancel(ctx, "620")
	if err != nil || d.State != provider.StateNotInstalled || d.Name != "Portal 2" {
		t.Fatalf("cancel request: %+v %v", d, err)
	}
	if len(l.uris) != 1 {
		t.Errorf("uris = %v", l.uris)
	}
	if g, _ := s.Game(ctx, "620"); g.State != provider.StateNotInstalled {
		t.Errorf("state after cancel = %s", g.State)
	}
	if !waitEvent(evs, events.InstallCancelled, "620") {
		t.Error("no install.cancelled for the dropped request")
	}

	// A queued download is cancelled through an uninstall.
	d, err = s.Cancel(ctx, "1145360")
	if err != nil || d.State != provider.StateUninstalling {
		t.Fatalf("cancel download: %+v %v", d, err)
	}
	if l.uris[len(l.uris)-1] != "steam://uninstall/1145360" {
		t.Errorf("uris = %v", l.uris)
	}
	if _, err := s.Cancel(ctx, "1145360"); err != nil || len(l.uris) != 2 {
		t.Errorf("second cancel: %v, uris %v", err, l.uris)
	}
	in.RemoveManifest(t, in.Extra, 1145360)
	if err := s.tracker.Scan(); err != nil {
		t.Fatal(err)
	}
	if !waitEvent(evs, events.InstallCancelled, "1145360") {
		t.Error("no install.cancelled when the partial download disappeared")
	}

	// The update of an installed game is not cancelled.
	in.WriteManifest(t, in.Root, 440, "Team Fortress 2", int(FlagFullyInstalled|FlagUpdateRequired|FlagDownloading), 100, 10)
	if err := s.tracker.Scan(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cancel(ctx, "440"); !errors.Is(err, provider.ErrBusy) {
		t.Errorf("update: %v", err)
	}
}

func waitEvent(evs <-chan events.Event, typ, id string) bool {
	for {
		select {
		case ev := <-evs:
			if ref, ok := ev.Data.(events.GameRef); ok && ev.Type == typ && ref.ID == id {
				return true
			}
		default:
			return false
		}
	}
}
