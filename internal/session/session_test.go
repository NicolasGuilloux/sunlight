//go:build !windows

package session

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakePlanner launches "sleep" games (process watch) and "steam" games
// (watched by a fake finder).
type fakePlanner struct {
	mu      sync.Mutex
	lastEnv provider.SunshineEnv
	steam   *provider.LaunchPlan // plan of steam/ack, set by the test
}

func (f *fakePlanner) Plan(_ context.Context, p, id string, env provider.SunshineEnv) (provider.LaunchPlan, error) {
	f.mu.Lock()
	f.lastEnv = env
	f.mu.Unlock()
	switch {
	case p == "emu" && id == "long":
		return provider.LaunchPlan{Provider: p, GameID: id, Name: "Long game", Command: []string{"sleep", "30"},
			Watch: provider.Watch{Kind: provider.WatchProcess}, Ready: provider.ReadyConfig{DebounceMS: 30}}, nil
	case p == "emu" && id == "slow":
		return provider.LaunchPlan{Provider: p, GameID: id, Name: "Slow game", Command: []string{"sleep", "30"},
			Watch: provider.Watch{Kind: provider.WatchProcess}, Ready: provider.ReadyConfig{TimeoutSeconds: 90}}, nil
	case p == "emu" && id == "short":
		return provider.LaunchPlan{Provider: p, GameID: id, Name: "Short game", Command: []string{"sh", "-c", "exit 3"},
			Watch: provider.Watch{Kind: provider.WatchProcess}}, nil
	case p == "steam" && id == "570":
		return provider.LaunchPlan{Provider: p, GameID: id, Name: "Dota 2", Command: []string{"true"},
			Watch: provider.Watch{Kind: provider.WatchSteam, SteamAppID: 570}}, nil
	case p == "steam" && id == "ack" && f.steam != nil:
		return *f.steam, nil
	case p == "emu":
		return provider.LaunchPlan{}, provider.ErrNotInstalled
	}
	return provider.LaunchPlan{}, provider.ErrUnknownProvider
}

// fakeFinder simulates the processes of a game started by Steam.
type fakeFinder struct {
	mu         sync.Mutex
	alive      bool
	terminated int
}

func (f *fakeFinder) set(alive bool) { f.mu.Lock(); f.alive = alive; f.mu.Unlock() }
func (f *fakeFinder) find(provider.Watch) (bool, []int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.alive {
		return true, []int{4242}, nil
	}
	return false, nil, nil
}
func (f *fakeFinder) terminate([]int, bool) {
	f.mu.Lock()
	f.alive = false
	f.terminated++
	f.mu.Unlock()
}

type env struct {
	m      *Manager
	client Client
	broker *events.Broker
	evs    <-chan events.Event
	plan   *fakePlanner
}

func newEnv(t *testing.T) *env { return newEnvWith(t, nil) }

// newEnvWith is newEnv with a hook to set up the manager before it serves.
func newEnvWith(t *testing.T, configure func(*Manager)) *env {
	t.Helper()
	dir, err := os.MkdirTemp("", "sl") // short path: sun_path is ~104 bytes on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	b := events.NewBroker()
	evs, cancelSub := b.Subscribe(64)
	t.Cleanup(cancelSub)
	p := &fakePlanner{}
	m := &Manager{Planner: p, Events: b, Log: quietLog(), StopTimeout: 5 * time.Second}
	if configure != nil {
		configure(m)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go m.Serve(ctx, ln)
	return &env{m: m, client: Client{Socket: sock, Log: quietLog()}, broker: b, evs: evs, plan: p}
}

func (e *env) waitEvent(t *testing.T, typ string) events.Event {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-e.evs:
			if ev.Type == typ {
				return ev
			}
		case <-timeout:
			t.Fatalf("no %s event", typ)
		}
	}
}

func fastRunner(f finder) *Runner {
	return &Runner{Log: quietLog(), Poll: 10 * time.Millisecond, Grace: 500 * time.Millisecond,
		StartTimeout: 500 * time.Millisecond, finder: f}
}

type launchResult struct {
	res Result
	err error
}

func (e *env) launch(ctx context.Context, p, id string, r *Runner) <-chan launchResult {
	out := make(chan launchResult, 1)
	go func() {
		res, err := e.client.Launch(ctx, p, id, map[string]string{
			"SUNSHINE_CLIENT_WIDTH": "2560", "SUNSHINE_CLIENT_HEIGHT": "1440", "SUNSHINE_CLIENT_FPS": "120",
			"SUNSHINE_CLIENT_HDR": "true", "SUNSHINE_APP_NAME": "Sunlight",
		}, r)
		out <- launchResult{res, err}
	}()
	return out
}

func wait(t *testing.T, ch <-chan launchResult) launchResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("launch did not return")
	}
	return launchResult{}
}

func TestLaunchProcessGameAndStopFromAPI(t *testing.T) {
	e := newEnv(t)
	done := e.launch(context.Background(), "emu", "long", fastRunner(&fakeFinder{}))
	ev := e.waitEvent(t, events.GameStarted)
	s := ev.Data.(Session)
	if s.Name != "Long game" || s.State != StateRunning || s.PID == 0 {
		t.Fatalf("started session %+v", s)
	}
	if s.Stream.Width != 2560 || s.Stream.FPS != 120 || !s.Stream.HDR || s.Stream.Vars != nil {
		t.Errorf("stream info %+v", s.Stream)
	}
	if env := e.plan.lastEnv; env.Height != 1440 || env.Vars["SUNSHINE_APP_NAME"] != "Sunlight" {
		t.Errorf("planner env %+v", env)
	}
	if !e.m.Running("emu", "long") || len(e.m.Sessions()) != 1 {
		t.Fatal("session not tracked")
	}
	n, err := e.m.StopGame(context.Background(), "emu", "long")
	if err != nil || n != 1 {
		t.Fatalf("stop: %d %v", n, err)
	}
	r := wait(t, done)
	if r.err != nil || r.res.Reason != "stopped" {
		t.Fatalf("launch result %+v", r)
	}
	stopped := e.waitEvent(t, events.GameStopped).Data.(Session)
	if stopped.EndReason != "stopped" || stopped.EndedAt == nil {
		t.Errorf("stopped session %+v", stopped)
	}
	if e.m.Running("emu", "long") {
		t.Error("session still tracked")
	}
	if _, err := e.m.StopGame(context.Background(), "emu", "long"); !errors.Is(err, provider.ErrNotRunning) {
		t.Errorf("second stop: %v", err)
	}
}

func TestLaunchProcessGameExits(t *testing.T) {
	e := newEnv(t)
	ended := make(chan Session, 1)
	e.m.OnEnd = func(s Session) { ended <- s }
	r := wait(t, e.launch(context.Background(), "emu", "short", fastRunner(&fakeFinder{})))
	if r.err != nil || r.res.Reason != "exited" || r.res.ExitCode != 3 {
		t.Fatalf("result %+v", r)
	}
	s := e.waitEvent(t, events.GameStopped).Data.(Session)
	if s.EndReason != "exited" || s.ExitCode != 3 {
		t.Errorf("session %+v", s)
	}
	select {
	case h := <-ended:
		if h.ID != s.ID || h.EndedAt == nil {
			t.Errorf("OnEnd got %+v", h)
		}
	case <-time.After(5 * time.Second):
		t.Error("OnEnd not called")
	}
}

func TestSunshineTerminatesRunner(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := e.launch(ctx, "emu", "long", fastRunner(&fakeFinder{}))
	e.waitEvent(t, events.GameStarted)
	cancel() // SIGTERM from Sunshine
	if r := wait(t, done); r.err != nil || r.res.Reason != "stopped" {
		t.Fatalf("result %+v", r)
	}
	e.waitEvent(t, events.GameStopped)
}

func TestLaunchErrors(t *testing.T) {
	e := newEnv(t)
	r := wait(t, e.launch(context.Background(), "emu", "missing", fastRunner(&fakeFinder{})))
	if !errors.Is(r.err, provider.ErrNotInstalled) {
		t.Errorf("not installed: %v", r.err)
	}
	r = wait(t, e.launch(context.Background(), "", "", fastRunner(&fakeFinder{})))
	var re *RemoteError
	if !errors.As(r.err, &re) || re.Code != CodeNoPending {
		t.Errorf("no pending: %v", r.err)
	}
	r = wait(t, e.launch(context.Background(), "emu", "", fastRunner(&fakeFinder{})))
	if !errors.As(r.err, &re) || re.Code != CodeBadRequest {
		t.Errorf("half target: %v", r.err)
	}
	if len(e.m.Sessions()) != 0 {
		t.Error("failed launches left sessions")
	}
}

func TestPendingLaunch(t *testing.T) {
	e := newEnv(t)
	if _, err := e.m.RequestLaunch(context.Background(), "emu", "missing", "iPhone"); !errors.Is(err, provider.ErrNotInstalled) {
		t.Fatalf("request for a missing game: %v", err)
	}
	p, err := e.m.RequestLaunch(context.Background(), "emu", "short", "iPhone")
	if err != nil || p.Name != "Short game" || p.Client != "iPhone" {
		t.Fatalf("request: %+v %v", p, err)
	}
	e.waitEvent(t, events.LaunchRequested)
	if _, ok := e.m.PendingLaunch(); !ok {
		t.Fatal("pending not visible")
	}
	r := wait(t, e.launch(context.Background(), "", "", fastRunner(&fakeFinder{})))
	if r.err != nil || r.res.ExitCode != 3 {
		t.Fatalf("pending launch: %+v", r)
	}
	if _, ok := e.m.PendingLaunch(); ok {
		t.Error("pending launch not consumed")
	}
	e.m.PendingTTL = time.Millisecond
	if _, err := e.m.RequestLaunch(context.Background(), "emu", "short", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, ok := e.m.PendingLaunch(); ok {
		t.Error("expired pending launch still visible")
	}
}

func TestWatchedGame(t *testing.T) {
	e := newEnv(t)
	f := &fakeFinder{}
	done := e.launch(context.Background(), "steam", "570", fastRunner(f))
	time.Sleep(50 * time.Millisecond)
	f.set(true) // Steam started the game
	s := e.waitEvent(t, events.GameStarted).Data.(Session)
	if s.PID != 4242 {
		t.Errorf("pid %d", s.PID)
	}
	f.set(false) // the player quit
	if r := wait(t, done); r.err != nil || r.res.Reason != "exited" {
		t.Fatalf("result %+v", r)
	}
}

func TestWatchedGameNeverStarts(t *testing.T) {
	e := newEnv(t)
	r := wait(t, e.launch(context.Background(), "steam", "570", fastRunner(&fakeFinder{})))
	if !errors.Is(r.err, ErrStartTimeout) {
		t.Fatalf("want start timeout, got %+v", r)
	}
	if s := e.waitEvent(t, events.GameStopped).Data.(Session); s.EndReason != "failed" || s.Error == "" {
		t.Errorf("session %+v", s)
	}
}

func TestWatchedGameAlreadyRunningIsAttached(t *testing.T) {
	e := newEnv(t)
	f := &fakeFinder{alive: true}
	done := e.launch(context.Background(), "steam", "570", fastRunner(f))
	e.waitEvent(t, events.GameStarted)
	n, err := e.m.StopGame(context.Background(), "steam", "")
	if err != nil || n != 1 {
		t.Fatalf("stop: %d %v", n, err)
	}
	if r := wait(t, done); r.res.Reason != "stopped" {
		t.Fatalf("result %+v", r)
	}
	if f.terminated == 0 {
		t.Error("game processes not terminated")
	}
}

// A runner that dies without reporting leaves an orphaned session, which
// `sunlight stop` stops locally.
func TestOrphanedSessionStoppedByCLI(t *testing.T) {
	e := newEnv(t)
	f := &fakeFinder{alive: true}
	cn, err := e.client.dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cn.send(Message{Type: MsgLaunch, Provider: "steam", ID: "570"})
	if m, err := cn.recv(); err != nil || m.Type != MsgPlan {
		t.Fatalf("plan: %+v %v", m, err)
	}
	cn.send(Message{Type: MsgStarted, PID: 1})
	e.waitEvent(t, events.GameStarted)
	cn.Close() // runner killed
	for i := 0; i < 100 && e.m.Sessions()[0].State != StateOrphaned; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if st := e.m.Sessions()[0].State; st != StateOrphaned {
		t.Fatalf("state %s", st)
	}
	// The API cannot reach a runner and has no local stop configured.
	if _, err := e.m.StopGame(context.Background(), "steam", "570"); err == nil {
		t.Error("API stop of an orphaned session should fail without LocalStop")
	}
	n, err := e.client.Stop(context.Background(), "", "", fastRunner(f))
	if err != nil || n != 1 {
		t.Fatalf("cli stop: %d %v", n, err)
	}
	if f.terminated == 0 {
		t.Error("game not terminated locally")
	}
	if len(e.m.Sessions()) != 0 {
		t.Error("orphaned session kept")
	}
	if _, err := e.client.Stop(context.Background(), "", "", fastRunner(f)); !errors.Is(err, ErrNotRunning) {
		t.Errorf("stop with nothing running: %v", err)
	}
}

func TestListenRefusesLiveSocket(t *testing.T) {
	e := newEnv(t)
	if _, err := Listen(e.client.Socket); err == nil {
		t.Fatal("second server took over a live socket")
	}
}

func TestClientWithoutServer(t *testing.T) {
	c := Client{Socket: filepath.Join(t.TempDir(), "none.sock")}
	if _, err := c.Launch(context.Background(), "a", "b", nil, fastRunner(&fakeFinder{})); err == nil {
		t.Fatal("expected a connection error")
	}
}

// The launch shell gets the wrapper of the live session of its game, and
// nothing for another game or once the session is over.
func TestWrapper(t *testing.T) {
	e := newEnv(t)
	wrapper := []string{"gamescope", "-W", "2560", "-H", "1440", "-f"}
	e.plan.steam = &provider.LaunchPlan{Provider: "steam", GameID: "ack", Name: "Wrapped", Command: []string{"true"},
		Wrapper: wrapper, Watch: provider.Watch{Kind: provider.WatchSteam, SteamAppID: 7}}
	ctx := context.Background()
	if w, err := e.client.Wrapper(ctx, "steam", "ack"); err != nil || w != nil {
		t.Fatalf("before the launch: %q %v", w, err)
	}
	f := &fakeFinder{}
	f.set(true)
	done := e.launch(ctx, "steam", "ack", fastRunner(f))
	e.waitEvent(t, events.GameStarted)
	if w, err := e.client.Wrapper(ctx, "steam", "ack"); err != nil || !reflect.DeepEqual(w, wrapper) {
		t.Errorf("wrapper %q %v, want %q", w, err, wrapper)
	}
	if w, _ := e.client.Wrapper(ctx, "steam", "570"); w != nil {
		t.Errorf("another game: %q", w)
	}
	f.set(false)
	wait(t, done)
	if w, _ := e.client.Wrapper(ctx, "steam", "ack"); w != nil {
		t.Errorf("after the end: %q", w)
	}
}
