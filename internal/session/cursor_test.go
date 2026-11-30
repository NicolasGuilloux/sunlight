//go:build !windows

package session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// fakeHider replaces display.HideIdleCursor and records its runs.
func fakeHider(t *testing.T) (running *atomic.Int32, idle *atomic.Int64) {
	running, idle = new(atomic.Int32), new(atomic.Int64)
	orig := hideIdleCursor
	hideIdleCursor = func(d time.Duration, stop <-chan struct{}) error {
		idle.Store(int64(d))
		running.Add(1)
		<-stop
		running.Add(-1)
		return nil
	}
	t.Cleanup(func() { hideIdleCursor = orig })
	return running, idle
}

// The server's --hide-idle-cursor reaches the runner with the plan, which
// hides the idle cursor from the game's start to its end.
func TestIdleCursorWhileTheGameRuns(t *testing.T) {
	running, idle := fakeHider(t)
	e := newEnvWith(t, func(m *Manager) { m.HideIdleCursor = 3 * time.Second })
	f := &fakeFinder{}
	r := fastRunner(f)
	r.StartTimeout = 5 * time.Second
	done := e.launch(context.Background(), "steam", "570", r)
	time.Sleep(150 * time.Millisecond)
	if n := running.Load(); n != 0 {
		t.Fatalf("hiding before the game runs (%d)", n)
	}
	f.set(true)
	waitFor(t, "the hiding", func() bool { return running.Load() == 1 })
	if d := time.Duration(idle.Load()); d != 3*time.Second {
		t.Errorf("idle %s, want the server's 3s", d)
	}
	f.set(false)
	wait(t, done)
	if n := running.Load(); n != 0 {
		t.Errorf("still hiding after the end (%d)", n)
	}
}

// No hiding when it is off, nor for a hold session (desktop, Big Picture).
func TestIdleCursorOffOrHold(t *testing.T) {
	running, _ := fakeHider(t)
	f := &fakeFinder{}
	f.set(true)
	stop := make(chan struct{})
	go func() { time.Sleep(200 * time.Millisecond); close(stop) }()
	plan := provider.LaunchPlan{Name: "Dota 2", Command: []string{"true"}, Watch: provider.Watch{Kind: provider.WatchSteam, SteamAppID: 570}}
	if _, err := fastRunner(f).Run(plan, func(int) {
		if running.Load() != 0 {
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
		if running.Load() != 0 {
			t.Error("hiding in a hold session")
		}
	}, stop); err != nil {
		t.Fatal(err)
	}
}
