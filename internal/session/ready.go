package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Ready reasons (game.ready "reason", session "ready_reason"). Every reason
// but ReadyTimeout is a detection: the game is on screen.
const (
	ReadyFullscreen = provider.ProbeFullscreen // a window of the game covers the display
	ReadyWindow     = provider.ProbeWindow     // a window of the game is visible
	ReadyImage      = provider.ProbeImage      // the display looks like the reference image
	ReadyLog        = provider.ProbeLog        // the log line appeared
	ReadyCommand    = provider.ProbeCommand    // the command exited with 0
	ReadyImmediate  = "immediate"              // nothing to wait for (the desktop)
	// ReadyTimeout: detection gave up at the deadline. It does not mean the
	// game is on screen: clients offer to show the stream anyway.
	ReadyTimeout = "timeout"
)

// validReason reports whether a runner's reason is known.
func validReason(r string) bool {
	switch r {
	case ReadyFullscreen, ReadyWindow, ReadyImage, ReadyLog, ReadyCommand, ReadyImmediate, ReadyTimeout:
		return true
	}
	return false
}

// Detection tells what the ready probes did: which one matched, or what
// each one saw before the deadline (so a client can tell the user why).
type Detection struct {
	// Match is "any", "all" or "immediate".
	Match string `json:"match"`
	// Probes are the configured probes, in order.
	Probes    []ProbeResult `json:"probes,omitempty"`
	ElapsedMS int64         `json:"elapsed_ms"`
	// Error is a problem common to the probes (no display to inspect).
	Error string `json:"error,omitempty"`
	// Compositor says where the window probes read the screen: "kwin"
	// (what KWin shows, with the X11 stack), or "x11" and why KWin is not
	// followed.
	Compositor string `json:"compositor,omitempty"`
}

// ProbeResult is what one probe saw.
type ProbeResult struct {
	Type    string `json:"type"`
	Matched bool   `json:"matched"`
	// Checks is how many times it looked.
	Checks int `json:"checks"`
	// State (fullscreen, window) is the last state of the game's windows:
	// none, shown or fullscreen.
	State string `json:"state,omitempty"`
	// Score and BestScore (image): the last and the best similarity seen,
	// against Threshold.
	Score     *float64 `json:"score,omitempty"`
	BestScore *float64 `json:"best_score,omitempty"`
	Threshold float64  `json:"threshold,omitempty"`
	// Error is the last error (file missing, command not found...).
	Error string `json:"error,omitempty"`
}

// probe is one running detection.
type probe interface {
	// level probes report a condition that must hold for the debounce
	// (windows, image); the others report an event that stays matched
	// (log line, command exit).
	level() bool
	interval() time.Duration
	// check looks once and returns whether the condition holds now.
	check(e *probeEnv) bool
	result() *ProbeResult
	close()
}

// probeEnv is what probes share during one check round.
type probeEnv struct {
	pids    []int
	display display.Display
	dispErr error
	plan    provider.LaunchPlan
}

// readyWatch is one run of the readiness watcher.
type readyWatch struct {
	plan provider.LaunchPlan
	// pids lists the game's processes; called at most every Runner.Poll.
	pids    func() []int
	started <-chan struct{} // closed once the game runs
	done    <-chan struct{} // closed when the session is over
	timeout time.Duration
	report  func(reason string, d Detection)
}

// ReadyAfterStart is how long detection still runs for a game that
// started after the ready deadline.
var ReadyAfterStart = 30 * time.Second

// watchReady reports once when a probe says the game is on screen, or
// ReadyTimeout at the deadline (counted from the start of the session; for
// a game that starts after it, ReadyAfterStart from its start). It never
// reports anything before the game runs, and never after done is
// closed. Probe errors are recorded in the detection, never fatal:
// readiness must not fail or delay a launch.
func (r *Runner) watchReady(w readyWatch) {
	start := time.Now()
	deadline := time.NewTimer(w.timeout)
	defer deadline.Stop()
	cfg := w.plan.Ready.Effective()
	if cfg.Immediate {
		// Ready as soon as the game runs; one that never runs ends failed.
		select {
		case <-w.started:
			w.report(ReadyImmediate, Detection{Match: ReadyImmediate, ElapsedMS: time.Since(start).Milliseconds()})
		case <-w.done:
		}
		return
	}

	env := &probeEnv{plan: w.plan}
	probes := make([]probe, 0, len(cfg.Probes))
	needDisplay := false
	for _, pc := range cfg.Probes {
		p := r.newProbe(pc)
		probes = append(probes, p)
		switch pc.Type {
		case provider.ProbeFullscreen, provider.ProbeWindow, provider.ProbeImage:
			needDisplay = true
		}
	}
	defer func() {
		for _, p := range probes {
			p.close()
		}
	}()
	det := Detection{Match: cfg.Match}
	snapshot := func() Detection {
		d := det
		d.ElapsedMS = time.Since(start).Milliseconds()
		d.Probes = make([]ProbeResult, len(probes))
		for i, p := range probes {
			d.Probes[i] = *p.result()
		}
		return d
	}

	if needDisplay {
		if r.display != nil {
			env.display = r.display
		} else if d, err := display.Open(); err != nil {
			env.dispErr = err
			det.Error = err.Error()
			r.Log.Debug("game ready: no display to inspect", "err", err)
		} else {
			env.display = d
			defer d.Close()
		}
		if f, ok := env.display.(display.Follower); ok {
			f.Follow()
			det.Compositor = f.Compositor()
		}
	}

	debounce := time.Duration(cfg.DebounceMS) * time.Millisecond
	tickEvery := r.ReadyPoll
	for _, p := range probes {
		tickEvery = min(tickEvery, p.interval())
	}
	tick := time.NewTicker(tickEvery)
	defer tick.Stop()

	since := make([]time.Time, len(probes)) // matching since (level probes), matched at (latched ones)
	done := make([]bool, len(probes))       // satisfied (debounced or latched)
	next := make([]time.Time, len(probes))
	started := w.started
	running, expired := false, false
	var pidsAt time.Time
	for {
		select {
		case <-w.done:
			return
		case <-deadline.C:
			if !running {
				// The game has not started (Steam still launching it, or
				// waiting for an answer on the PC): a timeout now would show
				// a session that is not running as ready. Wait for the
				// start, then give the probes ReadyAfterStart.
				r.Log.Info("game ready: deadline passed before the game started", "name", w.plan.Name, "timeout", w.timeout)
				expired = true
				continue
			}
			r.Log.Info("game ready: nothing detected in time", "name", w.plan.Name, "timeout", w.timeout)
			w.report(ReadyTimeout, snapshot())
			return
		case <-started:
			running, started = true, nil
			if expired {
				deadline.Reset(ReadyAfterStart)
			}
		case now := <-tick.C:
			if !running {
				continue
			}
			if w.pids != nil && now.Sub(pidsAt) >= r.Poll {
				env.pids, pidsAt = w.pids(), now
			}
			last := -1
			for i, p := range probes {
				if done[i] && !p.level() {
					continue // latched
				}
				delay := time.Duration(cfg.Probes[i].DelayMS) * time.Millisecond
				if !p.level() && !since[i].IsZero() {
					// Latched, waiting for its delay_ms: no more checks.
					if now.Sub(since[i]) >= delay {
						done[i], last = true, i
						p.result().Matched = true
					}
					continue
				}
				if now.Before(next[i]) {
					continue
				}
				next[i] = now.Add(p.interval())
				ok := p.check(env)
				switch {
				case !p.level():
					if ok {
						since[i] = now
						if delay <= 0 {
							done[i], last = true, i
						}
					}
				case !ok:
					since[i], done[i] = time.Time{}, false
				default:
					if since[i].IsZero() {
						since[i] = now
					}
					if !done[i] && now.Sub(since[i]) >= debounce+delay {
						done[i], last = true, i
					}
				}
				if done[i] {
					p.result().Matched = true
				} else if p.level() {
					p.result().Matched = false
				}
			}
			reason := ""
			if cfg.Match == "all" {
				all := true
				for _, d := range done {
					all = all && d
				}
				if all && last >= 0 {
					reason = cfg.Probes[last].Type
				}
			} else if last >= 0 {
				reason = cfg.Probes[last].Type
			}
			if reason != "" {
				r.Log.Info("game ready", "name", w.plan.Name, "reason", reason)
				w.report(reason, snapshot())
				return
			}
		}
	}
}

func (r *Runner) newProbe(pc provider.ReadyProbe) probe {
	iv := func(def time.Duration) time.Duration {
		if pc.IntervalMS > 0 {
			return time.Duration(pc.IntervalMS) * time.Millisecond
		}
		return def
	}
	res := &ProbeResult{Type: pc.Type}
	switch pc.Type {
	case provider.ProbeFullscreen, provider.ProbeWindow:
		p := &windowProbe{res: res, every: iv(r.ReadyPoll), fullscreen: pc.Type == provider.ProbeFullscreen,
			anyOwner: pc.Owner == "any"}
		if pc.Title != "" {
			re, err := regexp.Compile(pc.Title)
			if err != nil {
				res.Error = "title: " + err.Error()
				return &brokenProbe{res: res}
			}
			p.title = re
		}
		return p
	case provider.ProbeImage:
		res.Threshold = pc.Threshold
		p := &imageProbe{res: res, every: iv(r.ReadyPoll * 8 / 5), threshold: pc.Threshold}
		if pc.Region != nil {
			p.region = *pc.Region
		}
		if pc.Template == nil || !pc.Template.Valid() {
			res.Error = "no reference image (" + pc.Image + ")"
			return &brokenProbe{res: res}
		}
		p.tmpl = *pc.Template
		return p
	case provider.ProbeLog:
		re, err := regexp.Compile(pc.Pattern)
		if err != nil {
			res.Error = "pattern: " + err.Error()
			return &brokenProbe{res: res}
		}
		return newLogProbe(res, expandHome(pc.Path), re, iv(r.ReadyPoll))
	case provider.ProbeCommand:
		return &commandProbe{res: res, every: iv(r.ReadyPoll * 4), poll: r.ReadyPoll, command: pc.Command, shell: pc.Shell,
			timeout: max(10*time.Second, iv(0)*5)}
	}
	res.Error = "unknown probe type"
	return &brokenProbe{res: res}
}

// brokenProbe never matches (a configuration the runner cannot use).
type brokenProbe struct{ res *ProbeResult }

func (p *brokenProbe) level() bool             { return false }
func (p *brokenProbe) interval() time.Duration { return time.Hour }
func (p *brokenProbe) check(*probeEnv) bool    { return false }
func (p *brokenProbe) result() *ProbeResult    { return p.res }
func (p *brokenProbe) close()                  {}

// windowProbe: fullscreen and window.
type windowProbe struct {
	res        *ProbeResult
	every      time.Duration
	fullscreen bool
	title      *regexp.Regexp
	anyOwner   bool
}

func (p *windowProbe) level() bool             { return true }
func (p *windowProbe) interval() time.Duration { return p.every }
func (p *windowProbe) result() *ProbeResult    { return p.res }
func (p *windowProbe) close()                  {}
func (p *windowProbe) check(e *probeEnv) bool {
	if e.display == nil {
		if e.dispErr != nil {
			p.res.Error = e.dispErr.Error()
		}
		return false
	}
	if !p.anyOwner && len(e.pids) == 0 {
		p.res.State = display.None.String()
		return false
	}
	p.res.Checks++
	st, err := e.display.Windows(display.Query{PIDs: e.pids, Title: p.title, AnyOwner: p.anyOwner})
	if err != nil {
		p.res.Error = err.Error()
		st = display.None
	}
	p.res.State = st.String()
	if p.fullscreen {
		return st == display.Fullscreen
	}
	return st >= display.Shown
}

// imageProbe compares a region of the display with the reference.
type imageProbe struct {
	res       *ProbeResult
	every     time.Duration
	region    imgmatch.Region
	tmpl      imgmatch.Gray
	threshold float64
}

func (p *imageProbe) level() bool             { return true }
func (p *imageProbe) interval() time.Duration { return p.every }
func (p *imageProbe) result() *ProbeResult    { return p.res }
func (p *imageProbe) close()                  {}
func (p *imageProbe) check(e *probeEnv) bool {
	if e.display == nil {
		if e.dispErr != nil {
			p.res.Error = e.dispErr.Error()
		}
		return false
	}
	p.res.Checks++
	img, err := e.display.Capture(p.region)
	if err != nil {
		p.res.Error = err.Error()
		return false
	}
	s := round3(imgmatch.Match(p.tmpl, img))
	p.res.Score = &s
	if p.res.BestScore == nil || s > *p.res.BestScore {
		b := s
		p.res.BestScore = &b
	}
	return s >= p.threshold
}

func round3(f float64) float64 { return float64(int(f*1000+0.5)) / 1000 }

// logProbe tails a file from where it ended at the launch.
type logProbe struct {
	res     *ProbeResult
	every   time.Duration
	path    string
	re      *regexp.Regexp
	offset  int64
	partial []byte
	// file is the file read so far: a log rotated at launch (renamed, then
	// created again) is a new file, read from its start.
	file os.FileInfo
}

// maxLogRead bounds what one check reads (a game spamming its log).
const maxLogRead = 1 << 20

func newLogProbe(res *ProbeResult, path string, re *regexp.Regexp, every time.Duration) *logProbe {
	p := &logProbe{res: res, every: every, path: path, re: re}
	if fi, err := os.Stat(path); err == nil {
		p.offset, p.file = fi.Size(), fi // only what the game writes from now on
	}
	return p
}

func (p *logProbe) level() bool             { return false }
func (p *logProbe) interval() time.Duration { return p.every }
func (p *logProbe) result() *ProbeResult    { return p.res }
func (p *logProbe) close()                  {}
func (p *logProbe) check(*probeEnv) bool {
	p.res.Checks++
	f, err := os.Open(p.path)
	if err != nil {
		p.res.Error = err.Error()
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		p.res.Error = err.Error()
		return false
	}
	p.res.Error = ""
	if fi.Size() < p.offset || (p.file != nil && !os.SameFile(p.file, fi)) { // truncated or replaced: start over
		p.offset, p.partial = 0, nil
	}
	p.file = fi
	if fi.Size() == p.offset {
		return false
	}
	buf := make([]byte, min(fi.Size()-p.offset, maxLogRead))
	n, err := f.ReadAt(buf, p.offset)
	if err != nil && !errors.Is(err, io.EOF) {
		p.res.Error = err.Error()
		return false
	}
	p.offset += int64(n)
	data := append(p.partial, buf[:n]...)
	lines := bytes.Split(data, []byte{'\n'})
	p.partial = append([]byte(nil), lines[len(lines)-1]...)
	if len(p.partial) > maxLogRead {
		p.partial = nil
	}
	for _, l := range lines[:len(lines)-1] {
		if p.re.Match(bytes.TrimRight(l, "\r")) {
			return true
		}
	}
	// A line still being written can already match.
	return p.re.Match(p.partial)
}

// commandProbe runs a command until it exits with 0. A run that is still
// going is waited for, never started twice.
type commandProbe struct {
	res     *ProbeResult
	every   time.Duration
	poll    time.Duration // while a run is going: how often to look for its end
	command string
	shell   bool
	timeout time.Duration
	running chan error
	cancel  context.CancelFunc
}

func (p *commandProbe) level() bool { return false }
func (p *commandProbe) interval() time.Duration {
	if p.running != nil {
		return p.poll
	}
	return p.every
}
func (p *commandProbe) result() *ProbeResult { return p.res }
func (p *commandProbe) close() {
	if p.cancel != nil {
		p.cancel()
	}
}

func (p *commandProbe) check(e *probeEnv) bool {
	if p.running != nil {
		select {
		case err := <-p.running:
			p.running = nil
			p.cancel()
			if err == nil {
				p.res.Error = ""
				return true
			}
			p.res.Error = err.Error()
		default:
			return false
		}
	}
	argv := provider.SplitArgs(p.command)
	if p.shell {
		argv = shellArgv(p.command)
	}
	if len(argv) == 0 {
		p.res.Error = "empty command"
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	pids := make([]string, len(e.pids))
	for i, pid := range e.pids {
		pids[i] = strconv.Itoa(pid)
	}
	cmd.Env = append(append(os.Environ(), e.plan.Env...),
		"SUNLIGHT_PROVIDER="+e.plan.Provider, "SUNLIGHT_GAME_ID="+e.plan.GameID,
		"SUNLIGHT_PIDS="+strings.Join(pids, " "))
	cmd.Dir = e.plan.Dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	p.res.Checks++
	if err := cmd.Start(); err != nil {
		cancel()
		p.res.Error = err.Error()
		return false
	}
	p.cancel = cancel
	ch := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		if err != nil {
			if msg := strings.TrimSpace(out.String()); msg != "" {
				if len(msg) > 200 {
					msg = msg[:200]
				}
				err = fmt.Errorf("%w: %s", err, msg)
			}
		}
		ch <- err
	}()
	p.running = ch
	return false
}

func shellArgv(s string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/C", s}
	}
	return []string{"sh", "-c", s}
}

// expandHome turns a leading "~/" into the home directory.
func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
