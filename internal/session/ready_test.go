package session

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func TestReadyStateDebounce(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	s := readyState{debounce: 750 * time.Millisecond, settle: 5 * time.Second}

	if r := s.observe(WindowNone, at(0)); r != "" {
		t.Fatalf("no window: %q", r)
	}
	// A splash flashes full screen for 500 ms, then disappears.
	for _, ms := range []int{100, 350, 600} {
		if r := s.observe(WindowFullscreen, at(ms)); r != "" {
			t.Fatalf("splash at %d ms: %q", ms, r)
		}
	}
	if r := s.observe(WindowNone, at(850)); r != "" {
		t.Fatalf("splash gone: %q", r)
	}
	// The game goes full screen and stays: ready after the debounce.
	if r := s.observe(WindowFullscreen, at(1000)); r != "" {
		t.Fatalf("first full screen sample: %q", r)
	}
	if r := s.observe(WindowFullscreen, at(1500)); r != "" {
		t.Fatalf("full screen for 500 ms: %q", r)
	}
	if r := s.observe(WindowFullscreen, at(1750)); r != ReadyFullscreen {
		t.Fatalf("full screen for 750 ms: %q", r)
	}
}

func TestReadyStateFullscreenInterruptedByWindow(t *testing.T) {
	t0 := time.Unix(1000, 0)
	s := readyState{debounce: time.Second, settle: 5 * time.Second}
	s.observe(WindowFullscreen, t0)
	s.observe(WindowShown, t0.Add(900*time.Millisecond)) // left full screen: debounce starts over
	if r := s.observe(WindowFullscreen, t0.Add(1100*time.Millisecond)); r != "" {
		t.Fatalf("debounce not reset: %q", r)
	}
	if r := s.observe(WindowFullscreen, t0.Add(2100*time.Millisecond)); r != ReadyFullscreen {
		t.Fatalf("got %q", r)
	}
}

func TestReadyStateWindowSettle(t *testing.T) {
	t0 := time.Unix(1000, 0)
	s := readyState{debounce: 750 * time.Millisecond, settle: 5 * time.Second}
	if r := s.observe(WindowShown, t0); r != "" {
		t.Fatalf("first window sample: %q", r)
	}
	// A launcher window that goes away does not count.
	s.observe(WindowShown, t0.Add(3*time.Second))
	s.observe(WindowNone, t0.Add(4*time.Second))
	if r := s.observe(WindowShown, t0.Add(6*time.Second)); r != "" {
		t.Fatalf("settle not reset after the window went away: %q", r)
	}
	if r := s.observe(WindowShown, t0.Add(10*time.Second)); r != "" {
		t.Fatalf("window for 4 s: %q", r)
	}
	if r := s.observe(WindowShown, t0.Add(11*time.Second)); r != ReadyWindow {
		t.Fatalf("window for 5 s: %q", r)
	}
}

// fakeWindows is a WindowInspector whose state the test sets.
type fakeWindows struct {
	mu      sync.Mutex
	st      WindowState
	err     error
	queries []WindowQuery
	closed  bool
}

func (f *fakeWindows) set(st WindowState) { f.mu.Lock(); f.st = st; f.mu.Unlock() }
func (f *fakeWindows) Inspect(q WindowQuery) (WindowState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	return f.st, f.err
}
func (f *fakeWindows) Close() error { f.mu.Lock(); f.closed = true; f.mu.Unlock(); return nil }
func (f *fakeWindows) lastQuery() (WindowQuery, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) == 0 {
		return WindowQuery{}, 0
	}
	return f.queries[len(f.queries)-1], len(f.queries)
}

func readyRunner(w WindowInspector) *Runner {
	r := &Runner{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Poll: 10 * time.Millisecond, ReadyPoll: 5 * time.Millisecond,
		ReadyDebounce: 40 * time.Millisecond, ReadySettle: 150 * time.Millisecond, windows: w}
	r.defaults()
	return r
}

// watch runs watchReady in the background and returns its reports.
type watchRun struct {
	started, done chan struct{}
	reports       chan string
	finished      chan struct{}
}

func startWatch(r *Runner, plan provider.LaunchPlan, pids []int, timeout time.Duration) *watchRun {
	w := &watchRun{started: make(chan struct{}), done: make(chan struct{}),
		reports: make(chan string, 4), finished: make(chan struct{})}
	go func() {
		defer close(w.finished)
		r.watchReady(readyWatch{plan: plan, pids: func() []int { return pids },
			started: w.started, done: w.done, timeout: timeout,
			report: func(reason string) { w.reports <- reason }})
	}()
	return w
}

func (w *watchRun) report(t *testing.T, within time.Duration) string {
	t.Helper()
	select {
	case r := <-w.reports:
		return r
	case <-time.After(within):
		t.Fatal("no ready report")
	}
	return ""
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
		t.Fatalf("extra report %q", r)
	default:
	}
}

var gamePlan = provider.LaunchPlan{Name: "Game", Watch: provider.Watch{Kind: provider.WatchSteam, SteamAppID: 570}}

func TestWatchReadyFullscreen(t *testing.T) {
	f := &fakeWindows{}
	w := startWatch(readyRunner(f), gamePlan, []int{200, 202}, 5*time.Second)
	f.set(WindowFullscreen)
	time.Sleep(80 * time.Millisecond)
	// Full screen before the game runs (another game's window, or the
	// processes not reported yet) is not reported, and not inspected.
	select {
	case r := <-w.reports:
		t.Fatalf("report before the game started: %q", r)
	default:
	}
	if _, n := f.lastQuery(); n != 0 {
		t.Fatalf("inspected %d times before the game started", n)
	}
	close(w.started)
	if r := w.report(t, 2*time.Second); r != ReadyFullscreen {
		t.Fatalf("reason %q", r)
	}
	w.finish(t)
	if q, _ := f.lastQuery(); len(q.PIDs) != 2 || q.PIDs[1] != 202 || q.Title != "" {
		t.Errorf("query %+v", q)
	}
	if !f.closed {
		t.Error("inspector not closed")
	}
}

func TestWatchReadySplashThenWindow(t *testing.T) {
	f := &fakeWindows{}
	w := startWatch(readyRunner(f), gamePlan, []int{200}, 5*time.Second)
	close(w.started)
	f.set(WindowFullscreen)
	time.Sleep(15 * time.Millisecond) // shorter than the debounce
	f.set(WindowShown)
	if r := w.report(t, 2*time.Second); r != ReadyWindow {
		t.Fatalf("reason %q", r)
	}
	w.finish(t)
}

func TestWatchReadyTimeout(t *testing.T) {
	f := &fakeWindows{}
	start := time.Now()
	w := startWatch(readyRunner(f), gamePlan, []int{200}, 100*time.Millisecond)
	close(w.started)
	if r := w.report(t, 2*time.Second); r != ReadyTimeout {
		t.Fatalf("reason %q", r)
	}
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("timeout after %s", d)
	}
	w.finish(t)
}

func TestWatchReadyTimeoutBeforeTheGameStarts(t *testing.T) {
	w := startWatch(readyRunner(&fakeWindows{}), gamePlan, nil, 50*time.Millisecond)
	if r := w.report(t, 2*time.Second); r != ReadyTimeout {
		t.Fatalf("reason %q", r)
	}
	w.finish(t)
}

func TestWatchReadyInspectorErrorFallsBackToTimeout(t *testing.T) {
	f := &fakeWindows{err: errors.New("BadWindow"), st: WindowFullscreen}
	w := startWatch(readyRunner(f), gamePlan, []int{200}, 100*time.Millisecond)
	close(w.started)
	if r := w.report(t, 2*time.Second); r != ReadyTimeout {
		t.Fatalf("reason %q", r)
	}
	w.finish(t)
}

func TestWatchReadyNoDisplay(t *testing.T) {
	// No fake inspector: the platform one. Without a display (no DISPLAY,
	// or a platform without detection) readiness waits for the deadline.
	t.Setenv("DISPLAY", "")
	if insp, err := newPlatformInspector(); err == nil {
		insp.Close()
		t.Skip("this platform inspects windows without DISPLAY")
	}
	w := startWatch(readyRunner(nil), gamePlan, []int{os.Getpid()}, 80*time.Millisecond)
	close(w.started)
	if got := w.report(t, 2*time.Second); got != ReadyTimeout {
		t.Fatalf("reason %q", got)
	}
	w.finish(t)
}

func TestWatchReadySessionEnds(t *testing.T) {
	f := &fakeWindows{}
	w := startWatch(readyRunner(f), gamePlan, []int{200}, 5*time.Second)
	close(w.started)
	time.Sleep(30 * time.Millisecond)
	close(w.done) // game exited or stopped before showing anything
	w.finish(t)
	_, n := f.lastQuery()
	time.Sleep(30 * time.Millisecond)
	if _, m := f.lastQuery(); m != n {
		t.Error("still inspecting after the session ended")
	}
}

func TestWatchReadyImmediate(t *testing.T) {
	f := &fakeWindows{}
	plan := provider.LaunchPlan{Name: "Desktop", Watch: provider.Watch{Kind: provider.WatchHold},
		Ready: provider.ReadyCheck{Immediate: true}}
	w := startWatch(readyRunner(f), plan, nil, 5*time.Second)
	time.Sleep(20 * time.Millisecond)
	select {
	case r := <-w.reports:
		t.Fatalf("report before the session runs: %q", r)
	default:
	}
	close(w.started)
	if r := w.report(t, time.Second); r != ReadyImmediate {
		t.Fatalf("reason %q", r)
	}
	w.finish(t)
	if _, n := f.lastQuery(); n != 0 {
		t.Errorf("inspected %d times for an immediate shortcut", n)
	}
}

func TestWatchReadyWindowTitle(t *testing.T) {
	// Big Picture: no game process, the window is matched by its title.
	f := &fakeWindows{st: WindowFullscreen}
	plan := provider.LaunchPlan{Name: "Steam Big Picture", Watch: provider.Watch{Kind: provider.WatchHold},
		Ready: provider.ReadyCheck{WindowTitle: "Steam Big Picture Mode"}}
	w := startWatch(readyRunner(f), plan, nil, 5*time.Second)
	close(w.started)
	if r := w.report(t, 2*time.Second); r != ReadyFullscreen {
		t.Fatalf("reason %q", r)
	}
	w.finish(t)
	if q, _ := f.lastQuery(); q.Title != "Steam Big Picture Mode" || len(q.PIDs) != 0 {
		t.Errorf("query %+v", q)
	}
}

func TestWindowHelpers(t *testing.T) {
	screen := rect{0, 0, 1920, 1080}
	for _, c := range []struct {
		r    rect
		want bool
	}{
		{rect{0, 0, 1920, 1080}, true},
		{rect{-8, -31, 1936, 1119}, true}, // decorations off screen
		{rect{0, 0, 1920, 1050}, false},   // maximized under a panel
		{rect{100, 100, 1280, 720}, false},
	} {
		if got := c.r.covers(screen); got != c.want {
			t.Errorf("%+v covers: %v", c.r, got)
		}
	}
	if (rect{0, 0, 1, 1}).bigEnough() || !(rect{0, 0, 640, 360}).bigEnough() {
		t.Error("bigEnough")
	}
	if !titleMatches("Steam Big Picture Mode", "steam big picture") || titleMatches("Steam", "Steam Big Picture Mode") || titleMatches("x", "") {
		t.Error("titleMatches")
	}
}
