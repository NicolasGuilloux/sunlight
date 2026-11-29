package steam

import (
	"bufio"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/steam/steamtest"
)

// silksongLog returns the lines of the real content log excerpt (Silksong
// installed into a second library on steam-headless, 2026-11-29) up to and
// including the first line containing until ("" for all).
func silksongLog(t *testing.T, until string) string {
	t.Helper()
	f, err := os.Open("testdata/content_log_silksong.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var b strings.Builder
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		b.WriteString(sc.Text() + "\n")
		if until != "" && strings.Contains(sc.Text(), until) {
			return b.String()
		}
	}
	if until != "" {
		t.Fatalf("%q not in the fixture", until)
	}
	return b.String()
}

func TestParseContentLog(t *testing.T) {
	cl := parseContentLog(strings.NewReader(silksongLog(t, "")), time.UTC)
	a := cl.Apps[1030300]
	if a == nil || a.Download != 2274106352 || a.Stage != 8225770198 || !a.Finished || a.active() ||
		!a.Started.Equal(time.Date(2026, 11, 29, 20, 31, 55, 0, time.UTC)) {
		t.Errorf("silksong %+v", a)
	}
	if cl.Deps[1070560] != 1030300 || cl.Deps[1391110] != 1030300 {
		t.Errorf("deps %v", cl.Deps)
	}
	if cl.Rate != 0 {
		t.Errorf("rate %v after the download", cl.Rate)
	}

	// During the download.
	cl = parseContentLog(strings.NewReader(silksongLog(t, "Current download rate: 264.160 Mbps")), time.UTC)
	a = cl.Apps[1030300]
	if !a.active() || a.Phase != phaseDownloading || math.Abs(cl.Rate-264.160e6/8) > 1 {
		t.Errorf("downloading %+v, rate %v", a, cl.Rate)
	}
	// Suspended by the scheduler while the runtimes install.
	cl = parseContentLog(strings.NewReader(silksongLog(t, "AppID 1391110 update started")), time.UTC)
	if a := cl.Apps[1030300]; a.active() || !a.Suspended {
		t.Errorf("silksong while the runtime installs %+v", a)
	}
	if a := cl.Apps[1391110]; !a.active() || a.Download != 192183760 {
		t.Errorf("runtime %+v", a)
	}
	// Verifying, committing.
	cl = parseContentLog(strings.NewReader(silksongLog(t, "AppID 1030300 App update changed : Running Update,Verifying Staged")), time.UTC)
	if a := cl.Apps[1030300]; a.Phase != phaseVerifying || !a.active() {
		t.Errorf("verifying %+v", a)
	}
}

// liveEnv: a Steam root whose second library gets Silksong's stub-like
// manifest (StateFlags 1026, no counters, as the client leaves it while
// downloading), and the content log.
type liveEnv struct {
	tr   *Tracker
	in   steamtest.Install
	logf string
	now  time.Time
	evs  <-chan events.Event
}

func newLiveEnv(t *testing.T) *liveEnv {
	t.Helper()
	in := steamtest.New(t, nil, nil)
	os.MkdirAll(filepath.Join(in.Root, "logs"), 0o755)
	b := events.NewBroker()
	evs, stop := b.Subscribe(256)
	t.Cleanup(stop)
	e := &liveEnv{in: in, logf: filepath.Join(in.Root, "logs", "content_log.txt"), now: time.Date(2026, 11, 29, 20, 31, 55, 0, time.Local), evs: evs}
	e.tr = &Tracker{Root: in.Root, Events: b}
	e.tr.now = func() time.Time { return e.now }
	in.WriteManifest(t, in.Extra, 1030300, "Hollow Knight: Silksong", int(FlagUpdateRequired|FlagUpdateStarted), 0, 0)
	e.tr.Scan()
	return e
}

func (e *liveEnv) log(t *testing.T, until string) {
	t.Helper()
	os.WriteFile(e.logf, []byte(silksongLog(t, until)), 0o644)
	// The cache keys on time and size: make each write visible.
	future := e.now.Add(time.Hour)
	os.Chtimes(e.logf, future, future)
}

func (e *liveEnv) scan(t *testing.T, after time.Duration) provider.Download {
	t.Helper()
	e.now = e.now.Add(after)
	e.tr.Scan()
	for _, d := range e.tr.Downloads() {
		if d.ID == "1030300" {
			return d
		}
	}
	t.Fatalf("no silksong download in %+v", e.tr.Downloads())
	return provider.Download{}
}

// staging writes Steam's staging folder: preallocated (sparse) files of
// the full size, with written bytes.
func (e *liveEnv) staging(t *testing.T, apparent, written int64) {
	t.Helper()
	dir := filepath.Join(e.in.Extra, "steamapps", "downloading", "1030300")
	os.MkdirAll(dir, 0o755)
	f, err := os.OpenFile(filepath.Join(dir, "data.bundle"), os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(apparent); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, written), 0); err != nil {
		t.Fatal(err)
	}
	f.Sync()
}

func TestLiveProgressFromStaging(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("allocation is not read on Windows")
	}
	e := newLiveEnv(t)
	if _, alloc, ok := dirAllocation(t.TempDir()); ok || alloc != 0 {
		t.Fatal("allocation of an empty folder")
	}
	const stage, download = 8225770198, 2274106352
	e.log(t, "Downloading 9804 chunks")
	e.staging(t, 64<<20, 0) // sparse: nothing written yet
	if _, alloc, ok := dirAllocation(filepath.Join(e.in.Extra, "steamapps", "downloading")); !ok || alloc > 1<<20 {
		t.Skipf("the filesystem does not create sparse files (allocated %d)", alloc)
	}
	d := e.scan(t, time.Second)
	if d.State != provider.StateDownloading || d.Progress.BytesTotal != download || d.Progress.BytesToStage != stage {
		t.Fatalf("started %+v", d)
	}
	e.staging(t, 64<<20, 32<<20)
	d = e.scan(t, 2*time.Second)
	p := d.Progress
	if p.BytesStaged < 32<<20 || p.BytesStaged > 34<<20 || p.BytesDownloaded != int64(float64(p.BytesStaged)/stage*download) || p.SpeedBps <= 0 || p.ETASeconds <= 0 {
		t.Errorf("progress %+v", p)
	}
	// The speed counts from the update's start (2 s), not from when the
	// app appeared (3 s).
	if want := float64(p.BytesDownloaded) / 2; p.SpeedBps < 0.95*want || p.SpeedBps > 1.05*want {
		t.Errorf("speed %v, want %v", p.SpeedBps, want)
	}
	select {
	case <-e.evs:
	default:
		t.Error("no event")
	}
	sawProgress := false
	for len(e.evs) > 0 {
		if ev := <-e.evs; ev.Type == events.DownloadProgress {
			sawProgress = true
		}
	}
	if !sawProgress {
		t.Error("no download.progress")
	}
	// Verifying: fully downloaded.
	e.log(t, "AppID 1030300 App update changed : Running Update,Verifying Staged")
	if d = e.scan(t, time.Second); d.Progress.Percent != 100 || d.State != provider.StateDownloading {
		t.Errorf("verifying %+v", d)
	}
	// Finished: the client writes the final manifest.
	e.log(t, "")
	e.in.WriteManifest(t, e.in.Extra, 1030300, "Hollow Knight: Silksong", int(FlagFullyInstalled), 0, 0)
	e.now = e.now.Add(time.Second)
	e.tr.Scan()
	if dl := e.tr.Downloads(); len(dl) != 0 {
		t.Errorf("downloads after the install %+v", dl)
	}
}

// Filesystems that allocate preallocated files up front (ext4, NTFS): the
// download rate from the log gives an estimate.
func TestLiveProgressFromRate(t *testing.T) {
	e := newLiveEnv(t)
	e.log(t, "Downloading 9804 chunks")
	dir := filepath.Join(e.in.Extra, "steamapps", "downloading", "1030300")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "data.bundle"), make([]byte, 1<<20), 0o644) // fully allocated
	if d := e.scan(t, time.Second); d.State != provider.StateDownloading || d.Progress.BytesDownloaded != 0 {
		t.Fatalf("before any rate %+v", d)
	}
	e.log(t, "Current download rate: 264.160 Mbps")
	e.scan(t, time.Second)
	d := e.scan(t, 10*time.Second)
	rate := 264.160e6 / 8
	if got := float64(d.Progress.BytesDownloaded); got < 10*rate*0.99 || got > 11*rate*1.01 {
		t.Errorf("estimate %v, want about %v", got, 10*rate)
	}
	// Never 100 % before the client says so.
	d = e.scan(t, time.Hour)
	total := 2274106352.0
	if d.Progress.BytesDownloaded != int64(0.99*total) {
		t.Errorf("capped estimate %+v", d.Progress)
	}
}

// Runtimes installed for the game are dependencies of it.
func TestDependencies(t *testing.T) {
	e := newLiveEnv(t)
	e.log(t, "AppID 1391110 update started")
	e.in.WriteManifest(t, e.in.Extra, 1391110, "Steam Linux Runtime 2.0 (soldier)", int(FlagUpdateRequired|FlagUpdateStarted), 0, 0)
	e.now = e.now.Add(time.Second)
	e.tr.Scan()
	var game, rt provider.Download
	for _, d := range e.tr.Downloads() {
		switch d.ID {
		case "1030300":
			game = d
		case "1391110":
			rt = d
		}
	}
	if !rt.Dependency || rt.DependencyOf != "1030300" || rt.State != provider.StateDownloading || rt.Progress.BytesTotal != 192183760 {
		t.Errorf("runtime %+v", rt)
	}
	if game.Dependency || game.State != provider.StateQueued || game.Hint != "Steam installs Steam Linux Runtime 2.0 (soldier) first." {
		t.Errorf("game %+v", game)
	}
	// Events name the dependency too.
	for len(e.evs) > 0 {
		ev := <-e.evs
		if sc, ok := ev.Data.(events.StateChange); ok && sc.ID == "1391110" && (!sc.Dependency || sc.DependencyOf != "1030300") {
			t.Errorf("event %+v", ev)
		}
	}
	// Without the log line: the only game being installed.
	e.tr.cl.Deps = nil
	if dep, parent := e.tr.dependencyOf(1391110, "Steam Linux Runtime 2.0 (soldier)"); !dep || parent != 1030300 {
		t.Errorf("dependency without the log: %v %d", dep, parent)
	}
	if dep, _ := e.tr.dependencyOf(1030300, "Hollow Knight: Silksong"); dep {
		t.Error("the game is a dependency")
	}
}
