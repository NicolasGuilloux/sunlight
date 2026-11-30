package session

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Runner executes launch plans on this machine.
type Runner struct {
	Log *slog.Logger
	// Poll is the process check period (default 1 s).
	Poll time.Duration
	// Grace is how long a stop waits after the polite request before
	// killing (default 10 s).
	Grace time.Duration
	// StartTimeout is the default wait for WatchSteam games (default 3 min).
	StartTimeout time.Duration
	// EndConfirm is how many polls in a row must find no process before a
	// WatchSteam game counts as ended (default 3), so a launcher handing over
	// to the game is not taken for an exit.
	EndConfirm int
	// ReadyTimeout is how long detection waits for the game before giving
	// up (default DefaultReadyTimeout; the plan's timeout_seconds and the
	// server's --ready-timeout, sent with the plan, win). ReadyPoll is the
	// base check period of the ready probes (default 250 ms).
	ReadyTimeout, ReadyPoll time.Duration
	// HideIdleCursor, when positive, hides the X cursor while the game runs
	// once the pointer has not moved for that long (display.HideIdleCursor).
	// The server sends its --hide-idle-cursor with the plan.
	HideIdleCursor time.Duration

	// attention, when set, is told when the launch waits for an answer on
	// the PC (code, detail) and when it no longer does ("", "").
	attention func(code, detail string)

	finder  finder          // platform default when nil (tests replace it)
	display display.Display // opened by the ready watcher when nil (tests replace it)
	cursor  struct {        // the idle cursor hiding of the running game
		stop chan struct{}
		wg   sync.WaitGroup
	}
}

// Result says how a game ended.
type Result struct {
	Reason   string // "exited" or "stopped"
	ExitCode int
}

// finder locates the processes of a game started by another program (Steam).
type finder interface {
	find(w provider.Watch) (alive bool, pids []int, err error)
	// terminate asks the processes to quit, or kills them when force is set.
	terminate(pids []int, force bool)
}

func (r *Runner) defaults() {
	if r.Log == nil {
		r.Log = slog.Default()
	}
	if r.Poll == 0 {
		r.Poll = time.Second
	}
	if r.Grace == 0 {
		r.Grace = 10 * time.Second
	}
	if r.StartTimeout == 0 {
		r.StartTimeout = 3 * time.Minute
	}
	if r.EndConfirm == 0 {
		r.EndConfirm = 3
	}
	if r.ReadyTimeout == 0 {
		r.ReadyTimeout = DefaultReadyTimeout
	}
	if r.ReadyPoll == 0 {
		r.ReadyPoll = 250 * time.Millisecond
	}
	if r.finder == nil {
		r.finder = platformFinder{}
	}
}

// DefaultReadyTimeout is the default deadline of game.ready: detection
// gives up after it (reason timeout).
const DefaultReadyTimeout = 2 * time.Minute

// ErrStartTimeout means the game processes never appeared.
var ErrStartTimeout = errors.New("the game did not start in time")

// Run starts the plan and blocks until the game ends, or until stop is
// closed, in which case it stops the game first. started is called once the
// game runs, with a pid when one is known.
func (r *Runner) Run(plan provider.LaunchPlan, started func(pid int), stop <-chan struct{}) (Result, error) {
	return r.RunReady(plan, started, nil, 0, stop)
}

// RunReady is Run that also reports, once, when the game is on screen
// (ready, with a Ready* reason and what the probes saw), or ReadyTimeout
// when detection gives up after timeout (0: the plan's timeout_seconds,
// else the runner's ReadyTimeout). ready is never called after RunReady
// returns.
func (r *Runner) RunReady(plan provider.LaunchPlan, started func(pid int), ready func(reason string, d Detection), timeout time.Duration, stop <-chan struct{}) (Result, error) {
	r.defaults()
	if r.HideIdleCursor > 0 && plan.Watch.Kind != provider.WatchHold {
		ready = r.startIdleCursor(ready)
		defer r.stopIdleCursor()
	}
	if ready == nil {
		return r.run(plan, started, stop)
	}
	if timeout <= 0 && plan.Ready.TimeoutSeconds > 0 {
		timeout = time.Duration(plan.Ready.TimeoutSeconds) * time.Second
	}
	if timeout <= 0 {
		timeout = r.ReadyTimeout
	}
	var root atomic.Int64 // pid of a WatchProcess game
	startedCh := make(chan struct{})
	var startOnce sync.Once
	onStarted := func(pid int) {
		root.Store(int64(pid))
		if started != nil {
			started(pid)
		}
		startOnce.Do(func() { close(startedCh) })
	}
	pids := func() []int {
		switch plan.Watch.Kind {
		case provider.WatchSteam:
			if _, p, err := r.finder.find(plan.Watch); err == nil {
				return p
			}
		case provider.WatchProcess, "":
			if pid := int(root.Load()); pid > 0 {
				return processTree(pid)
			}
		}
		return nil
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.watchReady(readyWatch{plan: plan, pids: pids, started: startedCh, done: done, timeout: timeout, report: ready})
	}()
	defer wg.Wait()
	defer close(done)
	return r.run(plan, onStarted, stop)
}

// hideIdleCursor is display.HideIdleCursor; tests replace it.
var hideIdleCursor = display.HideIdleCursor

// startIdleCursor starts hiding the idle cursor, the pointer counting as
// idle from now: one left still since before the launch (after a click on
// the desktop or on a dialog of Steam) goes idle later, or at once when
// ready reports the game on screen, unless it moved. It returns ready
// wrapped to tell the hiding (nil stays nil).
func (r *Runner) startIdleCursor(ready func(reason string, d Detection)) func(reason string, d Detection) {
	r.cursor.stop = make(chan struct{})
	shown := make(chan struct{})
	r.cursor.wg.Add(1)
	go func() {
		defer r.cursor.wg.Done()
		if err := hideIdleCursor(r.HideIdleCursor, r.cursor.stop, shown, r.Log); err != nil {
			r.Log.Info("cannot hide the idle cursor", "err", err)
		}
	}()
	if ready == nil {
		return nil
	}
	var once sync.Once
	return func(reason string, d Detection) {
		once.Do(func() { close(shown) })
		ready(reason, d)
	}
}

// stopIdleCursor stops the hiding and waits for the cursor to be shown.
func (r *Runner) stopIdleCursor() {
	close(r.cursor.stop)
	r.cursor.wg.Wait()
}

func (r *Runner) run(plan provider.LaunchPlan, started func(pid int), stop <-chan struct{}) (Result, error) {
	switch plan.Watch.Kind {
	case provider.WatchSteam:
		return r.runWatched(plan, started, stop)
	case provider.WatchHold:
		return r.runHold(plan, started, stop)
	case provider.WatchProcess, "":
		return r.runProcess(plan, started, stop)
	}
	return Result{}, fmt.Errorf("unknown watch kind %q", plan.Watch.Kind)
}

func (r *Runner) command(plan provider.LaunchPlan) (*exec.Cmd, error) {
	if len(plan.Command) == 0 {
		return nil, errors.New("launch plan has no command")
	}
	cmd := exec.Command(plan.Command[0], plan.Command[1:]...)
	cmd.Env = append(os.Environ(), plan.Env...)
	cmd.Dir = plan.Dir
	if plan.Detach {
		detach(cmd)
	} else if plan.Watch.Kind == provider.WatchProcess || plan.Watch.Kind == "" {
		ownGroup(cmd)
	}
	return cmd, nil
}

// runProcess: the game is the command itself.
func (r *Runner) runProcess(plan provider.LaunchPlan, started func(int), stop <-chan struct{}) (Result, error) {
	cmd, err := r.command(plan)
	if err != nil {
		return Result{}, err
	}
	// Our stdout/stderr go to Sunshine's log, which is where game output belongs.
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("start %s: %w", plan.Command[0], err)
	}
	r.Log.Info("game started", "name", plan.Name, "pid", cmd.Process.Pid)
	if started != nil {
		started(cmd.Process.Pid)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		return Result{Reason: "exited", ExitCode: exitCode(err)}, nil
	case <-stop:
		r.Log.Info("stopping game", "name", plan.Name, "pid", cmd.Process.Pid)
		terminateProcess(cmd.Process, false)
		select {
		case <-exited:
		case <-time.After(r.Grace):
			terminateProcess(cmd.Process, true)
			<-exited
		}
		return Result{Reason: "stopped"}, nil
	}
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

// runWatched: the command hands the game to another program and returns; the
// game is followed through its processes.
func (r *Runner) runWatched(plan provider.LaunchPlan, started func(int), stop <-chan struct{}) (Result, error) {
	w := plan.Watch
	alive, pids, err := r.finder.find(w)
	if err != nil {
		return Result{}, err
	}
	if alive {
		r.Log.Info("game already running, attaching", "name", plan.Name)
	} else {
		ack := newAckWatch(w) // from the log's end before the command
		if len(plan.Command) > 0 {
			if err := r.startCommand(plan); err != nil {
				return Result{}, err
			}
		}
		timeout := w.StartTimeout.Duration()
		if timeout <= 0 {
			timeout = r.StartTimeout
		}
		deadline := time.After(timeout)
		var ackDeadline <-chan time.Time
		if ack != nil && len(plan.Command) > 0 {
			ackDeadline = time.After(w.AckTimeout.Duration())
		}
		attention := ""        // Steam task waiting for an answer, as reported
		var answered time.Time // a log line ended the reported wait
		resent := false
		tick := time.NewTicker(r.Poll)
	wait:
		for {
			select {
			case <-stop:
				tick.Stop()
				r.stopWatched(w)
				return Result{Reason: "stopped"}, nil
			case <-deadline:
				tick.Stop()
				if ack != nil {
					ack.poll(time.Now())
					if ack.waiting != "" {
						return Result{}, &WaitingError{Task: ack.waiting, Timeout: timeout}
					}
				}
				return Result{}, fmt.Errorf("%w (%s, waited %s)", ErrStartTimeout, plan.Name, timeout)
			case <-ackDeadline:
				if ack.seen() {
					ackDeadline = nil
					continue
				}
				if alive, pids, err = r.finder.find(w); err == nil && alive {
					break wait
				}
				tick.Stop()
				e := &AckError{Code: CodeSteamNoResponse, Timeout: w.AckTimeout.Duration()}
				if steamLoggedOff(w.ConnectionLog) {
					e.Code = CodeSteamLoggedOff
				}
				r.Log.Warn("steam did not take the launch command", "name", plan.Name, "code", e.Code, "log", w.AckLog)
				return Result{}, e
			case now := <-tick.C:
				if ack != nil {
					ack.poll(now)
					if ackDeadline != nil && ack.acked {
						r.Log.Debug("steam took the launch command", "name", plan.Name)
						ackDeadline = nil
					}
					if task := ack.waitingFor(AttentionDelay, now); task != attention {
						if task == "" {
							answered = now
						}
						attention = task
						r.reportAttention(plan, task)
					}
					// Steam does not resume a launch that waited on the
					// EULA once the user accepts it: send it again, once.
					why := ""
					if accepted := ack.eula.accepted(); accepted && ack.waiting != "" {
						why = "eula accepted"
					} else if !answered.IsZero() && ack.waiting == "" &&
						now.Sub(answered) >= ResendQuiet && now.Sub(ack.appSeen) >= ResendQuiet {
						why = "steam silent after the answer"
					}
					if why != "" && !resent && len(plan.Command) > 0 {
						resent, answered = true, time.Time{}
						r.Log.Info("the user answered on the PC: sending the launch again", "name", plan.Name, "why", why)
						if err := r.startCommand(plan); err != nil {
							r.Log.Warn("send the launch again", "name", plan.Name, "err", err)
						}
						deadline = time.After(timeout)
						ack.waiting = "" // the old launch stays pending in Steam
						if attention != "" {
							attention = ""
							r.reportAttention(plan, "")
						}
					}
				}
				if alive, pids, err = r.finder.find(w); err != nil {
					r.Log.Debug("find game processes", "err", err)
				} else if alive {
					break wait
				}
			}
		}
		tick.Stop()
		if attention != "" {
			r.reportAttention(plan, "")
		}
	}
	pid := 0
	if len(pids) > 0 {
		pid = pids[0]
	}
	r.Log.Info("game running", "name", plan.Name, "pids", pids)
	if started != nil {
		started(pid)
	}
	tick := time.NewTicker(r.Poll)
	defer tick.Stop()
	gone := 0
	for {
		select {
		case <-stop:
			r.stopWatched(w)
			return Result{Reason: "stopped"}, nil
		case <-tick.C:
			alive, _, err := r.finder.find(w)
			if err != nil {
				r.Log.Debug("find game processes", "err", err)
				continue
			}
			if alive {
				gone = 0
				continue
			}
			if gone++; gone >= r.EndConfirm {
				r.Log.Info("game exited", "name", plan.Name)
				return Result{Reason: "exited"}, nil
			}
		}
	}
}

// ResendQuiet: once a log line ended a reported wait on the PC, how long
// Steam may stay silent about the app, with no game, before the runner
// sends the launch again.
var ResendQuiet = 15 * time.Second

// startCommand starts plan.Command, which hands the game to Steam (not the
// game itself), and reaps it in the background.
func (r *Runner) startCommand(plan provider.LaunchPlan) error {
	cmd, err := r.command(plan)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", plan.Command[0], err)
	}
	go cmd.Wait()
	return nil
}

// AttentionDelay is how long Steam must wait for an answer on the PC
// before the session reports it: Steam also "waits" on steps it answers
// itself in the same second (ShowInterstitials, CreatingProcess).
var AttentionDelay = 3 * time.Second

// reportAttention tells the server that the launch waits for an answer on
// the PC (task: Steam's step), or no longer does (task "").
func (r *Runner) reportAttention(plan provider.LaunchPlan, task string) {
	if task != "" {
		r.Log.Warn("steam waits for an answer on the PC", "name", plan.Name, "task", task)
	}
	if r.attention == nil {
		return
	}
	if task == "" {
		r.attention("", "")
		return
	}
	r.attention(CodeSteamWaitingUser, task)
}

// runHold: nothing to follow. Command (optional) is started and left alone;
// the session lasts until stop is closed (stop request, or Sunshine ending
// the stream), then StopCommand runs.
func (r *Runner) runHold(plan provider.LaunchPlan, started func(int), stop <-chan struct{}) (Result, error) {
	if len(plan.Command) > 0 {
		if err := r.startDetached(plan.Command, plan); err != nil {
			return Result{}, err
		}
	}
	r.Log.Info("shortcut running", "name", plan.Name)
	if started != nil {
		started(0)
	}
	<-stop
	r.Log.Info("ending shortcut", "name", plan.Name)
	r.runStopCommand(plan)
	return Result{Reason: "stopped"}, nil
}

// startDetached starts argv in its own session and reaps it in the
// background: `steam <uri>` forwards the URI and exits, or becomes the Steam
// client when none runs, which must outlive the runner.
func (r *Runner) startDetached(argv []string, plan provider.LaunchPlan) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), plan.Env...)
	cmd.Dir = plan.Dir
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", argv[0], err)
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			r.Log.Debug("command exited", "command", argv, "err", err)
		}
	}()
	return nil
}

// runStopCommand runs plan.StopCommand, if any, without waiting for it.
func (r *Runner) runStopCommand(plan provider.LaunchPlan) {
	if len(plan.StopCommand) == 0 {
		return
	}
	if err := r.startDetached(plan.StopCommand, plan); err != nil {
		r.Log.Warn("stop command", "name", plan.Name, "err", err)
		return
	}
	r.Log.Info("stop command started", "name", plan.Name, "command", plan.StopCommand)
}

// Stop stops a game described by plan when the runner that started it is
// gone. A process game is found by its process group (Watch.PID); a held
// shortcut only runs its StopCommand. It reports whether game processes
// were found; a held shortcut always counts as found (the session can end).
func (r *Runner) Stop(plan provider.LaunchPlan) (bool, error) {
	r.defaults()
	if plan.Watch.Kind == provider.WatchHold {
		r.runStopCommand(plan)
		return true, nil
	}
	if plan.Watch.Kind != provider.WatchSteam {
		pid := plan.Watch.PID
		if pid <= 0 || !groupAlive(pid) {
			return false, nil
		}
		r.Log.Info("stopping orphaned game", "name", plan.Name, "pid", pid)
		signalGroup(pid, false)
		deadline := time.Now().Add(r.Grace)
		for time.Now().Before(deadline) {
			time.Sleep(r.Poll / 2)
			if !groupAlive(pid) {
				return true, nil
			}
		}
		signalGroup(pid, true)
		return true, nil
	}
	alive, _, err := r.finder.find(plan.Watch)
	if err != nil || !alive {
		return false, err
	}
	r.stopWatched(plan.Watch)
	return true, nil
}

func (r *Runner) stopWatched(w provider.Watch) {
	alive, pids, err := r.finder.find(w)
	if err != nil || !alive {
		return
	}
	r.Log.Info("stopping game processes", "pids", pids)
	r.finder.terminate(pids, false)
	deadline := time.Now().Add(r.Grace)
	for time.Now().Before(deadline) {
		time.Sleep(r.Poll / 2)
		if alive, _, err := r.finder.find(w); err == nil && !alive {
			return
		}
	}
	if _, pids, err := r.finder.find(w); err == nil && len(pids) > 0 {
		r.Log.Warn("game did not quit, killing it", "pids", pids)
		r.finder.terminate(pids, true)
	}
}
