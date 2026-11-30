package session

import (
	"errors"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Ready reasons (game.ready "reason", session "ready_reason").
const (
	// ReadyFullscreen: a window of the game covers the whole display.
	ReadyFullscreen = "fullscreen"
	// ReadyWindow: a visible game window was found, not full screen, and
	// stayed for ReadySettle.
	ReadyWindow = "window"
	// ReadyTimeout: nothing was detected before the deadline; clients show
	// the stream anyway.
	ReadyTimeout = "timeout"
	// ReadyImmediate: nothing to wait for (the desktop shortcut).
	ReadyImmediate = "immediate"
)

// WindowState is what a WindowInspector saw of the game's windows.
type WindowState int

const (
	WindowNone       WindowState = iota // no visible window of the game
	WindowShown                         // a visible window, not full screen
	WindowFullscreen                    // a window covering its display (and focused, where that can be told)
)

func (s WindowState) String() string {
	switch s {
	case WindowShown:
		return "shown"
	case WindowFullscreen:
		return "fullscreen"
	}
	return "none"
}

// WindowQuery says which windows belong to the game: those of PIDs, and
// those whose title contains Title (case-insensitive), when set.
type WindowQuery struct {
	PIDs  []int
	Title string
}

// WindowInspector looks at the windows on the display (X11 on Linux,
// user32 on Windows).
type WindowInspector interface {
	Inspect(q WindowQuery) (WindowState, error)
	Close() error
}

// errNoDisplay: window detection is not possible here (no DISPLAY, or an
// unsupported platform). Readiness then falls back to the deadline.
var errNoDisplay = errors.New("no display to inspect")

// readyState is the debounce logic, separate from time and windows so it
// can be tested on its own. A full screen window must stay full screen for
// debounce (splash screens flash by); any visible window must stay visible
// for settle to count as a windowed game.
type readyState struct {
	debounce, settle    time.Duration
	fullSince, winSince time.Time
}

// observe records one inspection and returns a ready reason, or "".
func (s *readyState) observe(st WindowState, now time.Time) string {
	switch st {
	case WindowFullscreen:
		if s.fullSince.IsZero() {
			s.fullSince = now
		}
		if s.winSince.IsZero() {
			s.winSince = now
		}
		if now.Sub(s.fullSince) >= s.debounce {
			return ReadyFullscreen
		}
	case WindowShown:
		s.fullSince = time.Time{}
		if s.winSince.IsZero() {
			s.winSince = now
		}
	default:
		s.fullSince, s.winSince = time.Time{}, time.Time{}
		return ""
	}
	if now.Sub(s.winSince) >= s.settle {
		return ReadyWindow
	}
	return ""
}

// readyWatch is one run of the readiness watcher.
type readyWatch struct {
	plan provider.LaunchPlan
	// pids lists the game's processes; called at most every refresh.
	pids    func() []int
	started <-chan struct{} // closed once the game runs
	done    <-chan struct{} // closed when the session is over
	timeout time.Duration
	report  func(reason string)
}

// watchReady reports once when the game is on screen, or ReadyTimeout at
// the deadline (counted from the start of the session). It never reports
// a detected state before the game runs, and never after done is closed.
// Inspection errors only fall back to the deadline: readiness must never
// fail or delay a launch.
func (r *Runner) watchReady(w readyWatch) {
	deadline := time.NewTimer(w.timeout)
	defer deadline.Stop()
	if w.plan.Ready.Immediate {
		select {
		case <-w.started:
			w.report(ReadyImmediate)
		case <-deadline.C:
			w.report(ReadyTimeout)
		case <-w.done:
		}
		return
	}

	insp := r.windows
	if insp == nil {
		var err error
		if insp, err = newPlatformInspector(); err != nil {
			r.Log.Debug("game ready: no window detection, waiting for the deadline", "err", err, "timeout", w.timeout)
			insp = nil
		}
	}
	if insp != nil {
		defer insp.Close()
	}
	var tickC <-chan time.Time
	if insp != nil {
		tick := time.NewTicker(r.ReadyPoll)
		defer tick.Stop()
		tickC = tick.C
	}

	state := readyState{debounce: r.ReadyDebounce, settle: r.ReadySettle}
	started := w.started
	running := false
	var pids []int
	var pidsAt time.Time
	var lastErr string
	for {
		select {
		case <-w.done:
			return
		case <-deadline.C:
			r.Log.Info("game ready: nothing detected in time, showing the stream", "name", w.plan.Name, "timeout", w.timeout)
			w.report(ReadyTimeout)
			return
		case <-started:
			running, started = true, nil
		case now := <-tickC:
			if !running {
				continue
			}
			if w.pids != nil && now.Sub(pidsAt) >= r.Poll {
				pids, pidsAt = w.pids(), now
			}
			if len(pids) == 0 && w.plan.Ready.WindowTitle == "" {
				state.observe(WindowNone, now)
				continue
			}
			st, err := insp.Inspect(WindowQuery{PIDs: pids, Title: w.plan.Ready.WindowTitle})
			if err != nil {
				if err.Error() != lastErr {
					lastErr = err.Error()
					r.Log.Debug("game ready: inspect windows", "err", err)
				}
				st = WindowNone
			}
			if reason := state.observe(st, now); reason != "" {
				r.Log.Info("game ready", "name", w.plan.Name, "reason", reason)
				w.report(reason)
				return
			}
		}
	}
}
