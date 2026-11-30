package steam

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// A running Steam client reads the app manifests only when it starts:
// a stub manifest written next to it is ignored, and steam://install then
// opens the install dialog (seen on a real client, 2026-11-29). After a
// client restart, the client loads the stub and resumes it as an
// interrupted update, in the stub's library, without any dialog. So the
// manifest mode restarts the client once the stubs are written, when no
// game or stream runs.

// Restart timings (Config fields override them).
const (
	defaultRestartDelay = 5 * time.Second  // gathers installs requested together
	defaultRestartPoll  = 30 * time.Second // recheck while busy
	defaultClientBack   = 90 * time.Second // wait for a supervisor to restart the client
)

const (
	hintRestartWaiting = "Steam restarts to start the install as soon as no game or stream is running (%s)."
	hintRestarting     = "Restarting Steam to start the install."
	hintStubAttention  = "Steam has not picked up the install yet."
	hintRemoveWaiting  = "Steam restarts to remove the game, without its dialog, as soon as no game or stream is running (%s)."
	hintRemoving       = "Restarting Steam to remove the game."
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
		reason := s.busy()
		if reason == "" {
			break
		}
		if installs, removals := s.tracker.HoldRestart(reason, false); len(installs)+len(removals) == 0 {
			return // cancelled meanwhile
		}
		if reason != logged {
			s.log.Info("steam restart deferred: busy", "reason", reason)
			logged = reason
		}
		time.Sleep(poll)
	}
	installs, removals := s.tracker.HoldRestart("", true)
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

// busy says why the client must not restart now ("" when it may): a
// Sunlight session or queued launch (Config.Busy), or a Steam game running.
func (s *Provider) busy() string {
	s.rmu.Lock()
	f := s.cfg.Busy
	s.rmu.Unlock()
	if f != nil {
		if r := f(); r != "" {
			return r
		}
	}
	if id := s.gameRunning(s.cfg.Root); id != 0 {
		return fmt.Sprintf("Steam app %d is running", id)
	}
	return ""
}

// SetBusy sets Config.Busy after New (the session manager comes later).
func (s *Provider) SetBusy(f func() string) {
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
		out, err := exec.CommandContext(ctx, sh.Path, sh.Args[1:]...).CombinedOutput()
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
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		out, err := exec.CommandContext(sctx, s.cfg.ClientCmd, "-shutdown").CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("%s -shutdown: %v: %s", s.cfg.ClientCmd, err, out)
		}
		if !waitClient(ctx, back, func() bool { return clientProcess(s.cfg.Root) != old }) {
			return fmt.Errorf("the steam client (pid %d) did not exit", old)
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
