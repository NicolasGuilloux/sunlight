package session

import (
	"errors"
	"image"
	"image/color"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// fakeDisplay is a display.Display whose windows and screen the test sets.
type fakeDisplay struct {
	mu      sync.Mutex
	st      display.State
	err     error
	screen  image.Image
	queries []display.Query
	regions []imgmatch.Region
	closed  bool
}

func (f *fakeDisplay) set(st display.State) { f.mu.Lock(); f.st = st; f.mu.Unlock() }
func (f *fakeDisplay) show(img image.Image) { f.mu.Lock(); f.screen = img; f.mu.Unlock() }
func (f *fakeDisplay) Windows(q display.Query) (display.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	return f.st, f.err
}
func (f *fakeDisplay) Capture(r imgmatch.Region) (image.Image, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regions = append(f.regions, r)
	if f.screen == nil {
		return nil, errors.New("nothing on screen")
	}
	return f.screen, nil
}
func (f *fakeDisplay) Close() error { f.mu.Lock(); f.closed = true; f.mu.Unlock(); return nil }
func (f *fakeDisplay) lastQuery() (display.Query, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) == 0 {
		return display.Query{}, 0
	}
	return f.queries[len(f.queries)-1], len(f.queries)
}

func readyRunner(d display.Display) *Runner {
	r := &Runner{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Poll: 10 * time.Millisecond,
		ReadyPoll: 5 * time.Millisecond, display: d}
	r.defaults()
	return r
}

type watchRun struct {
	started, done chan struct{}
	reports       chan readyReport
	finished      chan struct{}
}

type readyReport struct {
	reason string
	det    Detection
}

func startWatch(r *Runner, plan provider.LaunchPlan, pids []int, timeout time.Duration) *watchRun {
	w := &watchRun{started: make(chan struct{}), done: make(chan struct{}),
		reports: make(chan readyReport, 4), finished: make(chan struct{})}
	go func() {
		defer close(w.finished)
		r.watchReady(readyWatch{plan: plan, pids: func() []int { return pids },
			started: w.started, done: w.done, timeout: timeout,
			report: func(reason string, d Detection) { w.reports <- readyReport{reason, d} }})
	}()
	return w
}

func (w *watchRun) report(t *testing.T, within time.Duration) readyReport {
	t.Helper()
	select {
	case r := <-w.reports:
		return r
	case <-time.After(within):
		t.Fatal("no ready report")
	}
	return readyReport{}
}

func (w *watchRun) none(t *testing.T, during time.Duration) {
	t.Helper()
	select {
	case r := <-w.reports:
		t.Fatalf("unexpected report %+v", r)
	case <-time.After(during):
	}
}

func (w *watchRun) finish(t *testing.T) {
	t.Helper()
	select {
	case <-w.finished:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not return")
	}
	select {
	case r := <-w.reports:
		t.Fatalf("extra report %+v", r)
	default:
	}
}

func plan(cfg provider.ReadyConfig) provider.LaunchPlan {
	return provider.LaunchPlan{Provider: "steam", GameID: "570", Name: "Game",
		Watch: provider.Watch{Kind: provider.WatchSteam, SteamAppID: 570}, Ready: cfg}
}

func TestReadyFullscreenDefaultProbe(t *testing.T) {
	d := &fakeDisplay{}
	w := startWatch(readyRunner(d), plan(provider.ReadyConfig{DebounceMS: 40}), []int{200, 202}, 5*time.Second)
	d.set(display.Fullscreen)
	// Full screen before the game runs is not looked at.
	w.none(t, 60*time.Millisecond)
	if _, n := d.lastQuery(); n != 0 {
		t.Fatalf("inspected %d times before the game started", n)
	}
	close(w.started)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyFullscreen || r.det.Match != "any" || len(r.det.Probes) != 1 ||
		!r.det.Probes[0].Matched || r.det.Probes[0].State != "fullscreen" || r.det.Probes[0].Checks == 0 {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
	if q, _ := d.lastQuery(); len(q.PIDs) != 2 || q.PIDs[1] != 202 || q.Title != nil || q.AnyOwner {
		t.Errorf("query %+v", q)
	}
}

func TestReadyDebounceIgnoresSplash(t *testing.T) {
	d := &fakeDisplay{}
	w := startWatch(readyRunner(d), plan(provider.ReadyConfig{DebounceMS: 150}), []int{200}, 5*time.Second)
	close(w.started)
	// A splash flashes full screen for less than the debounce, three times.
	for range 3 {
		d.set(display.Fullscreen)
		time.Sleep(50 * time.Millisecond)
		d.set(display.Shown)
		time.Sleep(30 * time.Millisecond)
	}
	w.none(t, 50*time.Millisecond)
	start := time.Now()
	d.set(display.Fullscreen)
	if r := w.report(t, 2*time.Second); r.reason != ReadyFullscreen {
		t.Fatalf("reason %q", r.reason)
	}
	if el := time.Since(start); el < 140*time.Millisecond {
		t.Errorf("ready after %s, before the debounce", el)
	}
	w.finish(t)
}

func TestReadyWindowNoTimeBasedSettle(t *testing.T) {
	// A visible window is not "window" ready unless a window probe asks:
	// the default probe waits for full screen, then times out.
	d := &fakeDisplay{st: display.Shown}
	w := startWatch(readyRunner(d), plan(provider.ReadyConfig{DebounceMS: 20}), []int{200}, 200*time.Millisecond)
	close(w.started)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyTimeout || r.det.Probes[0].State != "shown" || r.det.Probes[0].Matched {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)

	// With a window probe and a title, the window is enough.
	w = startWatch(readyRunner(d), plan(provider.ReadyConfig{DebounceMS: 20,
		Probes: []provider.ReadyProbe{{Type: "window", Title: "^Main menu$"}}}), []int{200}, 5*time.Second)
	close(w.started)
	if r := w.report(t, 2*time.Second); r.reason != ReadyWindow {
		t.Fatalf("reason %q", r.reason)
	}
	w.finish(t)
	if q, _ := d.lastQuery(); q.Title == nil || q.Title.String() != "^Main menu$" || q.AnyOwner {
		t.Errorf("query %+v", q)
	}
}

// screen draws a synthetic screen: a title screen (menu) or a loading
// screen, at any resolution.
func screen(w, h int, menu bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(30 + 60*y/h)
			if menu && y > h/4 && y < h/3 {
				v = 230 // banner
			}
			if menu && x > w/3 && x < 2*w/3 && y > h/2 && y < h/2+h/10 && (x/(w/30))%2 == 0 {
				v = 10 // menu text
			}
			if !menu && x > w/2-w/20 && x < w/2+w/20 && y > h/2-h/20 && y < h/2+h/20 {
				v = 200 // spinner
			}
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return img
}

func TestReadyImageProbe(t *testing.T) {
	ref := imgmatch.Template(screen(1280, 720, true))
	d := &fakeDisplay{screen: screen(1920, 1080, false), st: display.Fullscreen}
	region := imgmatch.Region{X: 0, Y: 0, W: 1, H: 1}
	p := plan(provider.ReadyConfig{DebounceMS: 30, Probes: []provider.ReadyProbe{
		{Type: "image", Image: "menu.png", Region: &region, Template: &ref}}})
	w := startWatch(readyRunner(d), p, []int{200}, 5*time.Second)
	close(w.started)
	// Full screen loading screen: not the reference.
	w.none(t, 100*time.Millisecond)
	d.show(screen(1920, 1080, true))
	r := w.report(t, 2*time.Second)
	pr := r.det.Probes[0]
	if r.reason != ReadyImage || !pr.Matched || pr.Score == nil || *pr.Score < 0.9 || pr.Threshold != 0.9 || pr.BestScore == nil {
		t.Fatalf("report %+v (%+v)", r, pr)
	}
	w.finish(t)
	d.mu.Lock()
	if len(d.regions) == 0 || d.regions[0] != region {
		t.Errorf("regions %v", d.regions)
	}
	d.mu.Unlock()
}

func TestReadyImageWithoutTemplateNeverMatches(t *testing.T) {
	d := &fakeDisplay{screen: screen(100, 100, true)}
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "image", Image: "gone.png"}}})
	w := startWatch(readyRunner(d), p, []int{200}, 100*time.Millisecond)
	close(w.started)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyTimeout || r.det.Probes[0].Error == "" || r.det.Probes[0].Matched {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
}

func TestReadyLogProbeTailsFromLaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "emu.log")
	// An earlier run left the line in the log: it must not count.
	os.WriteFile(path, []byte("boot\nGame started: Zelda\n"), 0o644)
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "log", Path: path, Pattern: `Game started: \w+`}}})
	w := startWatch(readyRunner(&fakeDisplay{}), p, []int{200}, 5*time.Second)
	close(w.started)
	w.none(t, 60*time.Millisecond)
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("loading shaders\nGame sta")
	f.Sync()
	w.none(t, 40*time.Millisecond)
	f.WriteString("rted: Zelda\n")
	f.Close()
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyLog || !r.det.Probes[0].Matched {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
}

// delay_ms: OoT's log line comes ~7 s before its fade-in ends; the probe
// counts that long after its match.
func TestReadyProbeDelay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "longshot.log")
	os.WriteFile(path, nil, 0o644)
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "log", Path: path, Pattern: `Scene loaded`, DelayMS: 300}}})
	w := startWatch(readyRunner(&fakeDisplay{}), p, []int{200}, 5*time.Second)
	close(w.started)
	w.none(t, 100*time.Millisecond) // the probe took the file's end
	start := time.Now()
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("Scene loaded\n")
	f.Close()
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyLog || !r.det.Probes[0].Matched {
		t.Fatalf("report %+v", r)
	}
	// The match time is the tick's, which may come up to one poll before
	// the read that sees the line.
	if took := time.Since(start); took < 250*time.Millisecond {
		t.Errorf("ready %s after the line, want delay_ms", took)
	}
	w.finish(t)

	if err := (provider.ReadyProbe{Type: "log", Path: path, Pattern: "x", DelayMS: 70000}).Validate(); err == nil {
		t.Error("delay_ms over 60 s accepted")
	}
}

func TestReadyLogProbeTruncatedAndMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "game.log")
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "log", Path: path, Pattern: "^READY$"}}})
	w := startWatch(readyRunner(nil), p, nil, 5*time.Second)
	close(w.started)
	w.none(t, 40*time.Millisecond) // missing file: an error, no match
	os.WriteFile(path, []byte(string(make([]byte, 0))+"old old old old old old\n"), 0o644)
	time.Sleep(30 * time.Millisecond)
	os.WriteFile(path, []byte("READY\n"), 0o644) // rewritten, shorter
	if r := w.report(t, 2*time.Second); r.reason != ReadyLog {
		t.Fatalf("reason %q", r.reason)
	}
	w.finish(t)
}

// Longshot renames its log at each launch and writes a new one, which
// can grow past the old size before a check: it is still read from its
// start, where the ready line may be.
func TestReadyLogProbeRotatedLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "longshot_log.txt")
	filler := strings.Repeat("vk: start-up: pipelines compiling, a long line\n", 100)
	os.WriteFile(path, []byte("vi: 10 frames presented\n"+filler), 0o644) // the last run's
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "log", Path: path, Pattern: `vi: \d+ frames presented`}}})
	w := startWatch(readyRunner(nil), p, nil, 5*time.Second)
	close(w.started)
	w.none(t, 40*time.Millisecond)
	os.Rename(path, filepath.Join(dir, "longshot_log.1.txt"))
	// The new log, at once longer than the old one, with the line early.
	os.WriteFile(path+".tmp", []byte("boot\n[hos Presentation Thread] vi: 543 frames presented\n"+filler+filler), 0o644)
	os.Rename(path+".tmp", path)
	if r := w.report(t, 2*time.Second); r.reason != ReadyLog {
		t.Fatalf("reason %q", r.reason)
	}
	w.finish(t)
}

func TestReadyMatchAll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "game.log")
	os.WriteFile(path, nil, 0o644)
	d := &fakeDisplay{st: display.Fullscreen}
	p := plan(provider.ReadyConfig{Match: "all", DebounceMS: 20, Probes: []provider.ReadyProbe{
		{Type: "fullscreen"}, {Type: "log", Path: path, Pattern: "menu loaded"}}})
	w := startWatch(readyRunner(d), p, []int{200}, 5*time.Second)
	close(w.started)
	// Full screen alone is not enough.
	w.none(t, 100*time.Millisecond)
	os.WriteFile(path, []byte("menu loaded\n"), 0o644)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyLog || r.det.Match != "all" || !r.det.Probes[0].Matched || !r.det.Probes[1].Matched {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
}

func TestReadyMatchAllLevelProbeMustStillHold(t *testing.T) {
	path := filepath.Join(t.TempDir(), "game.log")
	os.WriteFile(path, nil, 0o644)
	d := &fakeDisplay{st: display.Fullscreen}
	p := plan(provider.ReadyConfig{Match: "all", DebounceMS: 20, Probes: []provider.ReadyProbe{
		{Type: "log", Path: path, Pattern: "menu loaded"}, {Type: "fullscreen"}}})
	w := startWatch(readyRunner(d), p, []int{200}, 5*time.Second)
	close(w.started)
	time.Sleep(60 * time.Millisecond)
	d.set(display.Shown) // the game left full screen
	time.Sleep(20 * time.Millisecond)
	os.WriteFile(path, []byte("menu loaded\n"), 0o644)
	w.none(t, 80*time.Millisecond)
	d.set(display.Fullscreen)
	if r := w.report(t, 2*time.Second); r.reason != ReadyFullscreen {
		t.Fatalf("reason %q", r.reason)
	}
	w.finish(t)
}

func TestReadyMatchAnyFirstWins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "game.log")
	os.WriteFile(path, nil, 0o644)
	d := &fakeDisplay{}
	p := plan(provider.ReadyConfig{DebounceMS: 20, Probes: []provider.ReadyProbe{
		{Type: "fullscreen"}, {Type: "log", Path: path, Pattern: "ready"}}})
	w := startWatch(readyRunner(d), p, []int{200}, 5*time.Second)
	close(w.started)
	time.Sleep(30 * time.Millisecond) // the watcher notes where the log ends
	os.WriteFile(path, []byte("ready\n"), 0o644)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyLog || r.det.Probes[0].Matched || !r.det.Probes[1].Matched {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
}

func TestReadyTimeoutTellsWhatWasTried(t *testing.T) {
	d := &fakeDisplay{st: display.Shown, screen: screen(64, 36, false)}
	ref := imgmatch.Template(screen(64, 36, true))
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{
		{Type: "fullscreen"}, {Type: "image", Image: "menu.png", Template: &ref}, {Type: "log", Path: "/nonexistent/x.log", Pattern: "x"}}})
	start := time.Now()
	w := startWatch(readyRunner(d), p, []int{200}, 150*time.Millisecond)
	close(w.started)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyTimeout || time.Since(start) < 150*time.Millisecond || r.det.ElapsedMS < 150 {
		t.Fatalf("report %+v", r)
	}
	pr := r.det.Probes
	if len(pr) != 3 || pr[0].State != "shown" || pr[1].BestScore == nil || *pr[1].BestScore >= 0.9 || pr[2].Error == "" {
		t.Fatalf("probes %+v", pr)
	}
	for _, p := range pr {
		if p.Matched {
			t.Errorf("%s matched", p.Type)
		}
	}
	w.finish(t)
}

// The deadline passing before the game runs (Spacewar on Mewenn: Steam
// waiting on its EULA) reports nothing: a session that never started must
// not look ready. Once the game starts, the probes get ReadyAfterStart.
func TestReadyTimeoutBeforeTheGameStarts(t *testing.T) {
	orig := ReadyAfterStart
	ReadyAfterStart = 100 * time.Millisecond
	t.Cleanup(func() { ReadyAfterStart = orig })
	w := startWatch(readyRunner(&fakeDisplay{}), plan(provider.ReadyConfig{}), nil, 50*time.Millisecond)
	w.none(t, 200*time.Millisecond)
	close(w.started)
	if r := w.report(t, 2*time.Second); r.reason != ReadyTimeout {
		t.Fatalf("reason %q", r.reason)
	}
	w.finish(t)

	// Never started: never ready, the watcher just ends with the session.
	w = startWatch(readyRunner(&fakeDisplay{}), plan(provider.ReadyConfig{}), nil, 50*time.Millisecond)
	w.none(t, 200*time.Millisecond)
	close(w.done)
	w.finish(t)
}

func TestReadyDisplayErrorsAreRecorded(t *testing.T) {
	d := &fakeDisplay{err: errors.New("BadWindow"), st: display.Fullscreen}
	w := startWatch(readyRunner(d), plan(provider.ReadyConfig{}), []int{200}, 80*time.Millisecond)
	close(w.started)
	r := w.report(t, 2*time.Second)
	if r.reason != ReadyTimeout || r.det.Probes[0].Error != "BadWindow" {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
}

func TestReadyNoDisplayStillRunsOtherProbes(t *testing.T) {
	t.Setenv("DISPLAY", "")
	if d, err := display.Open(); err == nil {
		d.Close()
		t.Skip("this machine has a display")
	}
	path := filepath.Join(t.TempDir(), "game.log")
	os.WriteFile(path, nil, 0o644)
	p := plan(provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "fullscreen"}, {Type: "log", Path: path, Pattern: "go"}}})
	r := readyRunner(nil) // the platform display, which is not there
	w := startWatch(r, p, []int{os.Getpid()}, 2*time.Second)
	close(w.started)
	time.Sleep(30 * time.Millisecond)
	os.WriteFile(path, []byte("go\n"), 0o644)
	got := w.report(t, 2*time.Second)
	if got.reason != ReadyLog || got.det.Error == "" || got.det.Probes[0].Error == "" {
		t.Fatalf("report %+v", got)
	}
	w.finish(t)
}

func TestReadySessionEnds(t *testing.T) {
	d := &fakeDisplay{}
	w := startWatch(readyRunner(d), plan(provider.ReadyConfig{}), []int{200}, 5*time.Second)
	close(w.started)
	time.Sleep(30 * time.Millisecond)
	close(w.done) // game exited or stopped before showing anything
	w.finish(t)
	_, n := d.lastQuery()
	time.Sleep(30 * time.Millisecond)
	if _, m := d.lastQuery(); m != n {
		t.Error("still inspecting after the session ended")
	}
}

func TestReadyImmediate(t *testing.T) {
	d := &fakeDisplay{}
	p := provider.LaunchPlan{Name: "Desktop", Watch: provider.Watch{Kind: provider.WatchHold},
		Ready: provider.ReadyConfig{Immediate: true}}
	w := startWatch(readyRunner(d), p, nil, 5*time.Second)
	w.none(t, 20*time.Millisecond)
	close(w.started)
	if r := w.report(t, time.Second); r.reason != ReadyImmediate || r.det.Match != "immediate" {
		t.Fatalf("report %+v", r)
	}
	w.finish(t)
	if _, n := d.lastQuery(); n != 0 {
		t.Errorf("inspected %d times for an immediate shortcut", n)
	}
}

func TestReadyTitleAnyOwner(t *testing.T) {
	// Big Picture: no game process, the window is matched by its title.
	d := &fakeDisplay{st: display.Fullscreen}
	p := provider.LaunchPlan{Name: "Steam Big Picture", Watch: provider.Watch{Kind: provider.WatchHold},
		Ready: provider.ReadyConfig{DebounceMS: 20, Probes: []provider.ReadyProbe{
			{Type: "fullscreen", Owner: "any", Title: "(?i)^Steam Big Picture Mode$"}}}}
	w := startWatch(readyRunner(d), p, nil, 5*time.Second)
	close(w.started)
	if r := w.report(t, 2*time.Second); r.reason != ReadyFullscreen {
		t.Fatalf("reason %q", r.reason)
	}
	w.finish(t)
	if q, _ := d.lastQuery(); q.Title == nil || !q.AnyOwner || len(q.PIDs) != 0 {
		t.Errorf("query %+v", q)
	}
}
