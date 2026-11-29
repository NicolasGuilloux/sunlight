//go:build !windows

package shortcuts

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/session"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeSteam records its arguments. Opening Big Picture writes its pid and
// keeps running, like a `steam` that becomes the client: it must survive
// the end of the session.
func fakeSteam(t *testing.T) (cmd, calls, pidFile string) {
	t.Helper()
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls.log")
	pidFile = filepath.Join(dir, "client.pid")
	cmd = filepath.Join(dir, "steam")
	script := "#!/bin/sh\necho \"$@\" >> " + calls + "\n" +
		"if [ \"$1\" = steam://open/bigpicture ]; then echo $$ > " + pidFile + "; exec sleep 30; fi\n"
	if err := os.WriteFile(cmd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if pid := readPID(pidFile); pid > 0 {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return cmd, calls, pidFile
}

func readPID(path string) int {
	b, _ := os.ReadFile(path)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

func waitFile(t *testing.T, path, want string) {
	t.Helper()
	for i := 0; i < 250; i++ {
		if b, _ := os.ReadFile(path); strings.Contains(string(b), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, _ := os.ReadFile(path)
	t.Fatalf("%s does not contain %q: %q", path, want, b)
}

type testEnv struct {
	m      *session.Manager
	client session.Client
	evs    <-chan events.Event
	ended  chan session.Session
}

func newTestEnv(t *testing.T, steamCmd string) *testEnv {
	t.Helper()
	reg, err := provider.NewRegistry(New(Config{Language: "fr", SteamCmd: steamCmd}))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "sl") // short: sun_path is ~104 bytes on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")
	ln, err := session.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	b := events.NewBroker()
	evs, unsub := b.Subscribe(64)
	t.Cleanup(unsub)
	e := &testEnv{client: session.Client{Socket: sock, Log: quiet()}, evs: evs, ended: make(chan session.Session, 4)}
	e.m = &session.Manager{Planner: reg, Events: b, Log: quiet(), StopTimeout: 5 * time.Second,
		OnEnd: func(s session.Session) { e.ended <- s }}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.m.Serve(ctx, ln)
	return e
}

func (e *testEnv) event(t *testing.T, typ string) session.Session {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-e.evs:
			if ev.Type == typ {
				return ev.Data.(session.Session)
			}
		case <-timeout:
			t.Fatalf("no %s event", typ)
		}
	}
}

type result struct {
	res session.Result
	err error
}

func (e *testEnv) launch(ctx context.Context, id string) <-chan result {
	out := make(chan result, 1)
	go func() {
		res, err := e.client.Launch(ctx, ProviderID, id, map[string]string{"SUNSHINE_CLIENT_WIDTH": "1920"},
			&session.Runner{Log: quiet()})
		out <- result{res, err}
	}()
	return out
}

func waitResult(t *testing.T, ch <-chan result) result {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("launch did not return")
	}
	return result{}
}

// Big Picture: opened through the steam command, held until a stop from
// the API, then closed with steam://close/bigpicture; Steam keeps running.
func TestLaunchBigPictureAndStop(t *testing.T) {
	steamCmd, calls, pidFile := fakeSteam(t)
	e := newTestEnv(t, steamCmd)
	done := e.launch(context.Background(), BigPicture)

	s := e.event(t, events.GameStarting)
	if s.Provider != ProviderID || s.GameID != BigPicture || s.Name != "Steam Big Picture" {
		t.Errorf("starting %+v", s)
	}
	s = e.event(t, events.GameStarted)
	if s.State != session.StateRunning {
		t.Errorf("started %+v", s)
	}
	waitFile(t, calls, "steam://open/bigpicture")
	select {
	case r := <-done:
		t.Fatalf("runner returned while the shortcut should be held: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	if !e.m.Running(ProviderID, BigPicture) {
		t.Fatal("session not tracked")
	}

	n, err := e.m.StopGame(context.Background(), ProviderID, BigPicture)
	if err != nil || n != 1 {
		t.Fatalf("stop: %d %v", n, err)
	}
	if r := waitResult(t, done); r.err != nil || r.res.Reason != "stopped" {
		t.Fatalf("result %+v", r)
	}
	waitFile(t, calls, "steam://close/bigpicture")
	if s := e.event(t, events.GameStopped); s.EndReason != "stopped" {
		t.Errorf("stopped %+v", s)
	}
	select {
	case s := <-e.ended:
		if s.Provider != ProviderID || s.GameID != BigPicture {
			t.Errorf("history got %+v", s)
		}
	case <-time.After(5 * time.Second):
		t.Error("session not handed to the play history")
	}
	pid := readPID(pidFile)
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		t.Error("the Steam client was killed with the session")
	}
}

// The desktop runs no command and lasts until Sunshine ends the stream.
func TestLaunchDesktopEndsWithStream(t *testing.T) {
	steamCmd, calls, _ := fakeSteam(t)
	e := newTestEnv(t, steamCmd)
	ctx, cancel := context.WithCancel(context.Background())
	done := e.launch(ctx, Desktop)
	if s := e.event(t, events.GameStarted); s.Name != "Bureau" {
		t.Errorf("started %+v", s)
	}
	select {
	case r := <-done:
		t.Fatalf("desktop returned early: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}
	cancel() // Sunshine terminates `sunlight launch`
	if r := waitResult(t, done); r.err != nil || r.res.Reason != "stopped" {
		t.Fatalf("result %+v", r)
	}
	e.event(t, events.GameStopped)
	if _, err := os.Stat(calls); !errors.Is(err, os.ErrNotExist) {
		t.Error("the desktop ran a steam command")
	}
}

// A shortcut whose runner is gone: `sunlight stop` runs the stop command,
// the server opens the close URI through its launcher.
func TestStopOrphanedShortcut(t *testing.T) {
	steamCmd, calls, _ := fakeSteam(t)
	ctx := context.Background()
	p := New(Config{SteamCmd: steamCmd})
	plan, _ := p.LaunchPlan(ctx, BigPicture, provider.SunshineEnv{})
	if found, err := (&session.Runner{Log: quiet()}).Stop(plan); !found || err != nil {
		t.Fatalf("runner stop: %v %v", found, err)
	}
	waitFile(t, calls, "steam://close/bigpicture")

	var opened []string
	open := func(_ context.Context, uri string) error { opened = append(opened, uri); return nil }
	if handled, found, err := StopOrphan(ctx, plan, open); !handled || !found || err != nil {
		t.Errorf("big picture: %v %v %v", handled, found, err)
	}
	desk, _ := p.LaunchPlan(ctx, Desktop, provider.SunshineEnv{})
	if handled, found, err := StopOrphan(ctx, desk, open); !handled || !found || err != nil {
		t.Errorf("desktop: %v %v %v", handled, found, err)
	}
	if handled, _, _ := StopOrphan(ctx, provider.LaunchPlan{Watch: provider.Watch{Kind: provider.WatchSteam}}, open); handled {
		t.Error("game plan handled as a shortcut")
	}
	if len(opened) != 1 || opened[0] != "steam://close/bigpicture" {
		t.Errorf("opened %v", opened)
	}
	failing := func(context.Context, string) error { return errors.New("no agent") }
	if _, found, err := StopOrphan(ctx, plan, failing); found || err == nil {
		t.Error("launcher failure not reported")
	}
}
