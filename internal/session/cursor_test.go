//go:build !windows

package session

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// fakeHider replaces display.HideIdleCursor and records its runs and
// whether it was told the game is on screen.
type fakeHider struct {
	running, readies atomic.Int32
	idle             atomic.Int64
}

func newFakeHider(t *testing.T) *fakeHider {
	h := &fakeHider{}
	orig := hideIdleCursor
	hideIdleCursor = func(d time.Duration, stop, ready <-chan struct{}, _ *slog.Logger) error {
		h.idle.Store(int64(d))
		h.running.Add(1)
		defer h.running.Add(-1)
		for {
			select {
			case <-stop:
				return nil
			case <-ready:
				ready = nil
				h.readies.Add(1)
			}
		}
	}
	t.Cleanup(func() { hideIdleCursor = orig })
	return h
}

// The server's --hide-idle-cursor reaches the runner with the plan, which
// hides the idle cursor from the runner's start (a pointer left still
// since before the launch counts as idle), tells it when the game is on
// screen, and stops at the end.
func TestIdleCursorFromTheStart(t *testing.T) {
	h := newFakeHider(t)
	e := newEnvWith(t, func(m *Manager) { m.HideIdleCursor = 3 * time.Second })
	f := &fakeFinder{}
	r := fastRunner(f)
	r.StartTimeout = 5 * time.Second
	r.display = &fakeDisplay{st: display.Fullscreen}
	done := e.launch(context.Background(), "steam", "570", r)
	waitFor(t, "the hiding before the game runs", func() bool { return h.running.Load() == 1 })
	if d := time.Duration(h.idle.Load()); d != 3*time.Second {
		t.Errorf("idle %s, want the server's 3s", d)
	}
	if h.readies.Load() != 0 {
		t.Fatal("ready before the game")
	}
	f.set(true)
	waitFor(t, "ready told to the hiding", func() bool { return h.readies.Load() == 1 })
	f.set(false)
	wait(t, done)
	if n := h.running.Load(); n != 0 {
		t.Errorf("still hiding after the end (%d)", n)
	}
}

// No hiding when it is off, nor for a hold session (desktop, Big Picture).
func TestIdleCursorOffOrHold(t *testing.T) {
	h := newFakeHider(t)
	f := &fakeFinder{}
	f.set(true)
	stop := make(chan struct{})
	go func() { time.Sleep(200 * time.Millisecond); close(stop) }()
	plan := provider.LaunchPlan{Name: "Dota 2", Command: []string{"true"}, Watch: provider.Watch{Kind: provider.WatchSteam, SteamAppID: 570}}
	if _, err := fastRunner(f).Run(plan, func(int) {
		if h.running.Load() != 0 {
			t.Error("hiding while off")
		}
	}, stop); err != nil {
		t.Fatal(err)
	}

	r := fastRunner(f)
	r.HideIdleCursor = time.Second
	stop = make(chan struct{})
	go func() { time.Sleep(200 * time.Millisecond); close(stop) }()
	hold := provider.LaunchPlan{Name: "Desktop", Watch: provider.Watch{Kind: provider.WatchHold}}
	if _, err := r.Run(hold, func(int) {
		time.Sleep(50 * time.Millisecond)
		if h.running.Load() != 0 {
			t.Error("hiding in a hold session")
		}
	}, stop); err != nil {
		t.Fatal(err)
	}
}
