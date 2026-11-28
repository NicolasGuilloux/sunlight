package steam

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/steam/steamtest"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

// sim drives a fake Steam install and a tracker with a fake clock.
type sim struct {
	t    *testing.T
	in   steamtest.Install
	clk  *clock
	tr   *Tracker
	evs  <-chan events.Event
	stop func()
}

func newSim(t *testing.T, rootApps []string) *sim {
	in := steamtest.New(t, rootApps, nil)
	clk := &clock{t: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
	b := events.NewBroker()
	tr := &Tracker{Root: in.Root, Events: b, now: clk.now}
	if err := tr.Scan(); err != nil {
		t.Fatal(err)
	}
	evs, stop := b.Subscribe(100)
	t.Cleanup(stop)
	return &sim{t: t, in: in, clk: clk, tr: tr, evs: evs, stop: stop}
}

// write updates a manifest and sets its mtime to the fake clock.
func (s *sim) write(appid int, name string, flags int, total, done int64) {
	s.in.WriteManifest(s.t, s.in.Root, appid, name, flags, total, done)
	p := filepath.Join(s.in.Root, "steamapps", fmt.Sprintf("appmanifest_%d.acf", appid))
	if err := os.Chtimes(p, s.clk.t, s.clk.t); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sim) scan(d time.Duration) []events.Event {
	s.t.Helper()
	s.clk.advance(d)
	if err := s.tr.Scan(); err != nil {
		s.t.Fatal(err)
	}
	var out []events.Event
	for {
		select {
		case e := <-s.evs:
			out = append(out, e)
		default:
			return out
		}
	}
}

func types(evs []events.Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Type)
	}
	return out
}

func has(evs []events.Event, typ string) bool {
	for _, e := range evs {
		if e.Type == typ {
			return true
		}
	}
	return false
}

func TestTrackerInstallLifecycle(t *testing.T) {
	s := newSim(t, []string{"570"})
	if evs := s.scan(time.Second); len(evs) != 0 {
		t.Fatalf("idle scan published %v", types(evs))
	}

	d := s.tr.Request(620, "Portal 2", false)
	if d.State != provider.StateRequested {
		t.Fatalf("request state = %s", d.State)
	}
	if dl := s.tr.Downloads(); len(dl) != 1 || dl[0].ID != "620" || dl[0].Hint != "" {
		t.Fatalf("downloads = %+v", dl)
	}

	// No reaction from the client for a while: attention hint.
	evs := s.scan(31 * time.Second)
	if !has(evs, events.InstallAttention) {
		t.Fatalf("expected attention event, got %v", types(evs))
	}
	if dl := s.tr.Downloads(); dl[0].Hint == "" {
		t.Error("hint not set")
	}

	// The user clicked Install: Steam writes a queued manifest.
	s.write(620, "Portal 2", 1026, 1000, 0)
	evs = s.scan(time.Second)
	if !has(evs, events.DownloadState) || !has(evs, events.LibraryChanged) {
		t.Fatalf("events = %v", types(evs))
	}
	if _, pending := s.tr.Pending(620); pending {
		t.Error("request should be cleared once the manifest exists")
	}
	if a := s.tr.Apps()[620]; a.State != provider.StateQueued {
		t.Errorf("state = %s", a.State)
	}

	// Bytes move: downloading with speed and ETA.
	s.write(620, "Portal 2", 1026, 1000, 250)
	evs = s.scan(time.Second)
	if !has(evs, events.DownloadProgress) {
		t.Fatalf("events = %v", types(evs))
	}
	s.write(620, "Portal 2", 1026, 1000, 500)
	s.scan(time.Second)
	dl := s.tr.Downloads()
	if len(dl) != 1 || dl[0].State != provider.StateDownloading {
		t.Fatalf("downloads = %+v", dl)
	}
	p := dl[0].Progress
	if p.Percent != 50 || p.SpeedBps != 250 || p.ETASeconds != 2 {
		t.Errorf("progress = %+v", p)
	}

	// Stalled for a long time: back to queued, speed 0.
	s.scan(25 * time.Second)
	if a := s.tr.Apps()[620]; a.State != provider.StateQueued || a.Download.Progress.SpeedBps != 0 {
		t.Errorf("stalled: state=%s progress=%+v", a.State, a.Download.Progress)
	}

	// Done.
	s.write(620, "Portal 2", 4, 0, 0)
	evs = s.scan(time.Second)
	if !has(evs, events.InstallFinished) {
		t.Fatalf("events = %v", types(evs))
	}
	if len(s.tr.Downloads()) != 0 {
		t.Errorf("downloads not empty: %+v", s.tr.Downloads())
	}
}

func TestTrackerUninstall(t *testing.T) {
	s := newSim(t, []string{"570"})
	d := s.tr.Request(570, "Dota 2", true)
	if d.State != provider.StateUninstalling {
		t.Errorf("state = %s", d.State)
	}
	if dl := s.tr.Downloads(); len(dl) != 1 || dl[0].State != provider.StateUninstalling {
		t.Fatalf("downloads = %+v", dl)
	}
	s.in.RemoveManifest(t, s.in.Root, 570)
	evs := s.scan(time.Second)
	if !has(evs, events.UninstallFinished) {
		t.Fatalf("events = %v", types(evs))
	}
	if len(s.tr.Downloads()) != 0 {
		t.Error("uninstall request not cleared")
	}
}

func TestTrackerRequestExpires(t *testing.T) {
	s := newSim(t, nil)
	s.tr.Request(620, "Portal 2", false)
	evs := s.scan(16 * time.Minute)
	if !has(evs, events.InstallExpired) || len(s.tr.Downloads()) != 0 {
		t.Errorf("events = %v downloads = %+v", types(evs), s.tr.Downloads())
	}
}

func TestTrackerIgnoresBrokenManifest(t *testing.T) {
	s := newSim(t, []string{"570"})
	p := filepath.Join(s.in.Root, "steamapps", "appmanifest_570.acf")
	if err := os.WriteFile(p, []byte(`"AppState" { "appid" "570"`), 0o644); err != nil {
		t.Fatal(err)
	}
	evs := s.scan(time.Second)
	if has(evs, events.UninstallFinished) {
		t.Error("a half-written manifest must not look like an uninstall")
	}
	if _, ok := s.tr.Apps()[570]; !ok {
		t.Error("app dropped")
	}
}

func TestTrackerSecondLibrary(t *testing.T) {
	in := steamtest.New(t, []string{"570"}, []string{"1145360", "413150"})
	tr := &Tracker{Root: in.Root}
	if err := tr.Scan(); err != nil {
		t.Fatal(err)
	}
	apps := tr.Apps()
	if len(apps) != 3 || apps[1145360].Manifest.Library != in.Extra {
		t.Fatalf("apps = %+v", apps)
	}
	libs, _ := tr.Libraries()
	if len(libs) != 2 {
		t.Errorf("libs = %+v", libs)
	}
	// Hades (1026, counters set but static) is queued; Stardew is paused.
	if apps[1145360].State != provider.StateQueued || apps[413150].State != provider.StatePaused {
		t.Errorf("states: %s %s", apps[1145360].State, apps[413150].State)
	}
	if len(tr.Downloads()) != 2 {
		t.Errorf("downloads = %+v", tr.Downloads())
	}
}
