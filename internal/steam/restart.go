package steam

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/i18n"
)

// A running Steam client reads the app manifests only when it starts:
// a stub manifest written next to it is ignored, and steam://install then
// opens the install dialog (seen on a real client, 2026-11-29). After a
// client restart, the client loads the stub and resumes it as an
// interrupted update, in the stub's library, without any dialog. So the
// manifest mode restarts the client once the stubs are written, when no
// game or stream runs.

// shutdownTimeout bounds `steam -shutdown`; pipeWaitDelay is how long its
// output pipes may stay open after it exits or is killed (variables for
// the tests).
var (
	shutdownTimeout = 30 * time.Second
	pipeWaitDelay   = 5 * time.Second
)

// Restart timings (Config fields override them).
const (
	defaultRestartDelay = 5 * time.Second  // gathers installs requested together
	defaultRestartPoll  = 30 * time.Second // recheck while busy
	defaultClientBack   = 90 * time.Second // wait for a supervisor to restart the client
)

// scheduleRestart restarts the client in the background once the stub
// manifests are written (one restart for every install requested meanwhile).
func (s *Provider) scheduleRestart() {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	if s.restartPending {
		s.restartAgain = true // a stub written during a restart needs another
		return
	}
	s.restartPending = true
	go s.restartLoop()
}

func (s *Provider) restartLoop() {
	for {
		s.restartOnce()
		s.rmu.Lock()
		if !s.restartAgain {
			s.restartPending = false
			s.rmu.Unlock()
			return
		}
		s.restartAgain = false
		s.rmu.Unlock()
	}
}

// restartOnce waits until the client may restart, then restarts it if a
// stub or a removal is still waiting for it. Removals happen while the
// client is down.
func (s *Provider) restartOnce() {
	delay, poll := s.cfg.RestartDelay, s.cfg.RestartPoll
	if delay == 0 {
		delay = defaultRestartDelay
	}
	if poll == 0 {
		poll = defaultRestartPoll
	}
	time.Sleep(delay)
	logged := ""
	for {
		why := s.busy()
		if why.IsZero() {
			break
		}
		reason := why.String(i18n.English)
		if installs, removals := s.tracker.HoldRestart(why, false); len(installs)+len(removals) == 0 {
			return // cancelled meanwhile
		}
		if reason != logged {
			s.log.Info("steam restart deferred: busy", "reason", reason)
			logged = reason
		}
		time.Sleep(poll)
	}
	installs, removals := s.tracker.HoldRestart(i18n.Text{}, true)
	if len(installs)+len(removals) == 0 {
		return // taken over, cancelled, or covered by the previous restart
	}
	s.log.Info("restarting the steam client", "installs", installs, "removals", removals)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	start := time.Now()
	removed := false
	err := s.restart(ctx, func() {
		removed = true
		s.removeApps(removals)
	})
	// From now on the requests expire as usual if the client does not take
	// the stubs over.
	s.tracker.ReleaseHolds()
	if err != nil {
		s.log.Warn("steam client restart failed", "err", err.Error())
	}
	if !removed {
		for _, id := range removals { // the client never went down: nothing removed
			s.log.Warn("steam uninstall not done: the client did not restart", "appid", id)
			s.tracker.dropRemoval(id)
		}
	}
	if err == nil {
		s.log.Info("steam client restarted", "took", time.Since(start).Round(time.Second).String())
	}
}

// busy says why the client must not restart now (empty when it may): a
// Sunlight session or queued launch (Config.Busy), or a Steam game running.
func (s *Provider) busy() i18n.Text {
	s.rmu.Lock()
	f := s.cfg.Busy
	s.rmu.Unlock()
	if f != nil {
		if r := f(); !r.IsZero() {
			return r
		}
	}
	if id := s.gameRunning(s.cfg.Root); id != 0 {
		return i18n.New(i18n.BusySteamApp, id)
	}
	return i18n.Text{}
}

// SetBusy sets Config.Busy after New (the session manager comes later).
func (s *Provider) SetBusy(f func() i18n.Text) {
	s.rmu.Lock()
	defer s.rmu.Unlock()
	s.cfg.Busy = f
}

// restartClient restarts the Steam client: Config.RestartCmd when set,
// else `<client> -shutdown`, then wait for the client to come back (a
// supervisor such as steam-headless' restarts it), and start it with
// `<client> -silent` if it does not.
// down, when set, runs while the client is stopped (after it wrote its
// manifests, before it starts again); never with Config.RestartCmd.
func (s *Provider) restartClient(ctx context.Context, down func()) error {
	if s.cfg.RestartCmd != "" {
		sh := shellCommand(s.cfg.RestartCmd)
		cmd := exec.CommandContext(ctx, sh.Path, sh.Args[1:]...)
		cmd.WaitDelay = pipeWaitDelay
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %v: %s", s.cfg.RestartCmd, err, out)
		}
		return nil
	}
	back := s.cfg.ClientBackTimeout
	if back == 0 {
		back = defaultClientBack
	}
	old := clientProcess(s.cfg.Root)
	if old != 0 {
		sctx, cancel := context.WithTimeout(ctx, shutdownTimeout)
		cmd := exec.CommandContext(sctx, s.cfg.ClientCmd, "-shutdown")
		// steam -shutdown can leave processes holding its output pipes:
		// without WaitDelay, CombinedOutput then waits for them forever,
		// past the timeout (seen on Mewenn, 2026-11-30: 93 minutes).
		cmd.WaitDelay = pipeWaitDelay
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			s.log.Warn("steam -shutdown failed", "cmd", s.cfg.ClientCmd, "err", err, "output", string(out))
		}
		gone := func() bool { return clientProcess(s.cfg.Root) != old }
		if !waitClient(ctx, back, gone) {
			// A client that took the shutdown only halfway (seen on Mewenn,
			// 2026-11-30: logged off, process alive) ignores every command
			// afterwards, and its supervisor does not restart it: end it.
			s.log.Warn("steam client did not exit: ending it", "pid", old)
			killClient(old, false)
			if !waitClient(ctx, killWait, gone) {
				killClient(old, true)
				if !waitClient(ctx, killWait, gone) {
					return fmt.Errorf("the steam client (pid %d) did not exit", old)
				}
			}
		}
	}
	if down != nil {
		down()
	}
	if waitClient(ctx, back, func() bool { p := clientProcess(s.cfg.Root); return p != 0 && p != old }) {
		return nil
	}
	s.log.Info("steam client not restarted by anything else: starting it", "cmd", s.cfg.ClientCmd)
	cmd := exec.Command(s.cfg.ClientCmd, "-silent")
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", s.cfg.ClientCmd, err)
	}
	go cmd.Wait()
	return nil
}

// waitClient polls cond every clientPoll until it holds or timeout.
func waitClient(ctx context.Context, timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(clientPoll):
		}
	}
}

var clientPoll = time.Second

// killWait is how long the client may take to exit once signaled.
var killWait = 15 * time.Second
