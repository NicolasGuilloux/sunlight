package steam

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// While a stream or a game runs, the restart waits: the stub stays (no
// expiry) and the download explains why.
func TestRestartWaitsWhileBusy(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	e.s.tracker.RequestTTL = 30 * time.Millisecond
	var busy atomic.Value
	busy.Store("a stream is running")
	e.s.SetBusy(func() i18n.Text { return i18n.Raw(busy.Load().(string)) })
	if _, err := e.s.InstallTo(context.Background(), "620", e.in.Root); err != nil {
		t.Fatal(err)
	}
	waitHint(t, e.s, "a stream is running")
	time.Sleep(50 * time.Millisecond)
	e.s.tracker.Scan()
	if e.restarts.Load() != 0 {
		t.Fatal("restarted while busy")
	}
	if _, err := os.Stat(ManifestPath(e.in.Root, 620)); err != nil {
		t.Fatalf("stub removed while waiting: %v", err)
	}
	e.noEvent(t, events.InstallExpired)

	// A Steam game started outside Sunlight counts too.
	e.running.Store(1030300)
	busy.Store("")
	waitHint(t, e.s, "Steam app 1030300 is running")
	e.running.Store(0)
	e.waitRestarts(t, 1)
	// Released: the request expires again if the client ignores the stub.
	e.s.tracker.Scan()
	time.Sleep(40 * time.Millisecond)
	e.s.tracker.Scan()
	e.event(t, events.InstallExpired)
}

func waitHint(t *testing.T, s *Provider, want string) {
	t.Helper()
	var dl []provider.Download
	for i := 0; i < 200; i++ {
		dl = s.Downloads()
		if len(dl) == 1 && strings.Contains(dl[0].Hint, want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("downloads %+v, want a hint with %q", dl, want)
}

// Installs requested together share one restart; a stub written during a
// restart gets another one, and a stub the client has not rewritten yet
// after its restart does not.
func TestRestartMergesInstalls(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	e.s.cfg.RestartDelay = 30 * time.Millisecond
	ctx := context.Background()
	if _, err := e.s.InstallTo(ctx, "620", e.in.Root); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.InstallTo(ctx, "400", e.in.Extra); err != nil {
		t.Fatal(err)
	}
	e.waitRestarts(t, 1)
	time.Sleep(50 * time.Millisecond) // the stubs stay untouched: no second restart
	e.waitRestarts(t, 1)
	if _, err := e.s.Cancel(ctx, "400"); err != nil {
		t.Fatal(err)
	}

	gate := make(chan struct{})
	e.gate.Store(&gate)
	if _, err := e.s.InstallTo(ctx, "570", e.in.Root); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200 && e.restarts.Load() < 2; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := e.s.InstallTo(ctx, "400", e.in.Extra); err != nil { // during the restart
		t.Fatal(err)
	}
	close(gate)
	e.waitRestarts(t, 3)
}

// A failed restart releases the stubs: they expire as usual.
func TestRestartFailure(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	e.s.tracker.RequestTTL = 30 * time.Millisecond
	e.failNext.Store(true)
	if _, err := e.s.InstallTo(context.Background(), "620", e.in.Root); err != nil {
		t.Fatal(err)
	}
	e.waitRestarts(t, 1)
	e.s.tracker.Scan()
	time.Sleep(40 * time.Millisecond)
	e.s.tracker.Scan()
	e.event(t, events.InstallExpired)
	if _, err := os.Stat(ManifestPath(e.in.Root, 620)); err == nil {
		t.Error("stub kept")
	}
}

// fakeClient: a client command that records its arguments, and a client
// process that exits on -shutdown and comes back when back is set.
type fakeClient struct {
	cmd, log string
	back     atomic.Bool
}

func newFakeClient(t *testing.T) *fakeClient {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script client")
	}
	dir := t.TempDir()
	f := &fakeClient{cmd: filepath.Join(dir, "steam"), log: filepath.Join(dir, "args")}
	os.WriteFile(f.cmd, []byte("#!/bin/sh\necho \"$@\" >> '"+f.log+"'\n"), 0o755)
	orig, origPoll := clientProcess, clientPoll
	clientPoll = time.Millisecond
	clientProcess = func(string) int {
		args := f.args()
		switch {
		case strings.Contains(args, "-silent"):
			return 300
		case !strings.Contains(args, "-shutdown"):
			return 100
		case f.back.Load():
			return 200
		}
		return 0
	}
	t.Cleanup(func() { clientProcess, clientPoll = orig, origPoll })
	return f
}

func (f *fakeClient) args() string {
	b, _ := os.ReadFile(f.log)
	return string(b)
}

func TestRestartClientSupervised(t *testing.T) {
	f := newFakeClient(t)
	f.back.Store(true) // steam-headless restarts the client itself
	s := &Provider{cfg: Config{ClientCmd: f.cmd, ClientBackTimeout: time.Second}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := s.restartClient(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := f.args(); got != "-shutdown\n" {
		t.Errorf("client called with %q", got)
	}
}

func TestRestartClientStartsIt(t *testing.T) {
	f := newFakeClient(t)
	s := &Provider{cfg: Config{ClientCmd: f.cmd, ClientBackTimeout: 30 * time.Millisecond}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := s.restartClient(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200 && !strings.Contains(f.args(), "-silent"); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if got := f.args(); got != "-shutdown\n-silent\n" {
		t.Errorf("client called with %q", got)
	}
}

func TestRestartCmd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	out := filepath.Join(t.TempDir(), "ran")
	s := &Provider{cfg: Config{RestartCmd: "echo restarted > '" + out + "'"}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := s.restartClient(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "restarted\n" {
		t.Errorf("restart command output %q", b)
	}
	s.cfg.RestartCmd = "exit 3"
	if err := s.restartClient(context.Background(), nil); err == nil {
		t.Error("failing restart command accepted")
	}
}

// After the restart the client needs a while before it takes the stub over
// (40 s on steam-headless): no install.attention before 2 minutes.
func TestStubAttentionWaitsForTheClient(t *testing.T) {
	e := newLibEnv(t, LibraryInstallManifest)
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	e.s.tracker.mu.Lock()
	e.s.tracker.now = func() time.Time { return time.Unix(0, clock.Load()) }
	e.s.tracker.mu.Unlock()
	if _, err := e.s.InstallTo(context.Background(), "620", e.in.Root); err != nil {
		t.Fatal(err)
	}
	e.waitRestarts(t, 1)
	e.s.tracker.Scan()
	clock.Add(int64(time.Minute))
	e.s.tracker.Scan()
	e.noEvent(t, events.InstallAttention)
	clock.Add(int64(90 * time.Second))
	e.s.tracker.Scan()
	if d := e.event(t, events.InstallAttention).Data.(provider.Download); d.HintCode != i18n.SteamStubAttention || d.Hint != "Steam has not picked up the install yet." {
		t.Errorf("attention %+v", d)
	}
}

// A `steam -shutdown` that never ends, or leaves a process holding its
// output, must not block the restart past its timeout.
func TestRestartClientShutdownHangs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script client")
	}
	cmd := filepath.Join(t.TempDir(), "steam")
	os.WriteFile(cmd, []byte("#!/bin/sh\nsleep 30 &\nsleep 30\n"), 0o755)
	origProc, origTimeout, origDelay := clientProcess, shutdownTimeout, pipeWaitDelay
	origKill, origKillWait, origPoll := killClient, killWait, clientPoll
	clientProcess = func(string) int { return 100 }
	var kills []bool
	killClient = func(pid int, force bool) { kills = append(kills, force) }
	shutdownTimeout, pipeWaitDelay = 100*time.Millisecond, 100*time.Millisecond
	killWait, clientPoll = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() {
		clientProcess, shutdownTimeout, pipeWaitDelay = origProc, origTimeout, origDelay
		killClient, killWait, clientPoll = origKill, origKillWait, origPoll
	})
	s := &Provider{cfg: Config{ClientCmd: cmd, ClientBackTimeout: 100 * time.Millisecond}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	start := time.Now()
	if err := s.restartClient(context.Background(), nil); err == nil {
		t.Error("client that never exits accepted")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("restart blocked %s", took)
	}
	if len(kills) != 2 || kills[0] || !kills[1] {
		t.Errorf("kills %v, want SIGTERM then SIGKILL", kills)
	}
}

// A client that takes the shutdown only halfway (logged off, process
// alive) is ended, then comes back through its supervisor.
func TestRestartClientHalfShutdown(t *testing.T) {
	f := newFakeClient(t)
	f.back.Store(true)
	stuck := atomic.Bool{}
	stuck.Store(true)
	fake := clientProcess
	clientProcess = func(root string) int {
		if stuck.Load() {
			return 100
		}
		return fake(root)
	}
	origKill, origKillWait := killClient, killWait
	var killed atomic.Int32
	killClient = func(pid int, force bool) {
		if pid == 100 && !force {
			killed.Add(1)
			stuck.Store(false)
		}
	}
	killWait = time.Second
	t.Cleanup(func() { killClient, killWait = origKill, origKillWait })
	s := &Provider{cfg: Config{ClientCmd: f.cmd, ClientBackTimeout: 50 * time.Millisecond}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := s.restartClient(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if killed.Load() != 1 {
		t.Errorf("client ended %d times, want 1", killed.Load())
	}
}
