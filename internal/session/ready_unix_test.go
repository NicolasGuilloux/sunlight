//go:build !windows

package session

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/events"
)

func TestGameReadyEventAndSessionFields(t *testing.T) {
	e := newEnv(t)
	f := &fakeDisplay{}
	r := fastRunner(&fakeFinder{})
	r.display, r.ReadyPoll = f, 5*time.Millisecond
	done := e.launch(context.Background(), "emu", "long", r)
	started := e.waitEvent(t, events.GameStarted).Data.(Session)
	if started.Ready || started.ReadyAt != nil {
		t.Fatalf("ready before anything was shown: %+v", started)
	}
	if s := e.m.Sessions(); len(s) != 1 || s[0].Ready {
		t.Fatalf("sessions %+v", s)
	}
	f.set(display.Fullscreen)
	ev := e.waitEvent(t, events.GameReady).Data.(ReadyEvent)
	if ev.Reason != ReadyFullscreen || ev.ID != started.ID || ev.Provider != "emu" || ev.GameID != "long" ||
		!ev.Ready || ev.ReadyAt == nil || ev.ReadyReason != ReadyFullscreen ||
		ev.Detection == nil || len(ev.Detection.Probes) != 1 || !ev.Detection.Probes[0].Matched {
		t.Fatalf("game.ready %+v", ev)
	}
	// The process tree of the game was inspected.
	if q, _ := f.lastQuery(); len(q.PIDs) == 0 || q.PIDs[0] != started.PID {
		t.Errorf("inspected %+v, game pid %d", q, started.PID)
	}
	s := e.m.Sessions()
	if len(s) != 1 || !s[0].Ready || s[0].ReadyReason != ReadyFullscreen || s[0].ReadyAt == nil {
		t.Fatalf("sessions %+v", s)
	}
	b, _ := json.Marshal(ev)
	for _, want := range []string{`"reason":"fullscreen"`, `"ready":true`, `"ready_reason":"fullscreen"`, `"ready_at":"`, `"id":"` + started.ID + `"`, `"provider":"emu"`, `"game_id":"long"`, `"detection":{"match":"any","probes":[{"type":"fullscreen","matched":true`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("game.ready JSON %s lacks %s", b, want)
		}
	}
	b, _ = json.Marshal(started)
	if !strings.Contains(string(b), `"ready":false`) || strings.Contains(string(b), "ready_at") {
		t.Errorf("session JSON before ready: %s", b)
	}
	e.m.StopGame(context.Background(), "emu", "long")
	wait(t, done)
	stopped := e.waitEvent(t, events.GameStopped).Data.(Session)
	if !stopped.Ready {
		t.Errorf("stopped session lost ready: %+v", stopped)
	}
}

func TestGameReadyTimeoutFromPlan(t *testing.T) {
	// A game's timeout_seconds wins over the server's deadline.
	e := newEnvWith(t, func(m *Manager) { m.ReadyTimeout = time.Hour })
	nc, err := net.Dial("unix", e.client.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	c := newConn(nc)
	c.send(Message{Type: MsgLaunch, Provider: "emu", ID: "slow"})
	plan, err := c.recv()
	if err != nil || plan.ReadyTimeoutMS != 90000 {
		t.Fatalf("plan %+v %v", plan, err)
	}
	c.send(Message{Type: MsgEnded, Reason: "exited", Session: plan.Session})
}

func TestGameReadyTimeoutFromServerFlag(t *testing.T) {
	// The runner uses the server's deadline, sent with the plan.
	e := newEnvWith(t, func(m *Manager) { m.ReadyTimeout = 100 * time.Millisecond })
	r := fastRunner(&fakeFinder{})
	r.display = &fakeDisplay{} // nothing ever shows
	start := time.Now()
	done := e.launch(context.Background(), "emu", "long", r)
	ev := e.waitEvent(t, events.GameReady).Data.(ReadyEvent)
	if ev.Reason != ReadyTimeout {
		t.Fatalf("reason %q", ev.Reason)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("timeout after %s: the server deadline did not reach the runner", d)
	}
	e.m.StopGame(context.Background(), "emu", "long")
	wait(t, done)
}

func TestGameReadyServerFallback(t *testing.T) {
	// A runner that never reports ready (an older binary): the server
	// marks the session ready (timeout) after its deadline and a grace.
	e := newEnvWith(t, func(m *Manager) { m.ReadyTimeout, m.readyGrace = 50*time.Millisecond, 20*time.Millisecond })
	nc, err := net.Dial("unix", e.client.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	c := newConn(nc)
	c.send(Message{Type: MsgLaunch, Provider: "emu", ID: "long"})
	plan, err := c.recv()
	if err != nil || plan.Type != MsgPlan || plan.ReadyTimeoutMS != 50 {
		t.Fatalf("plan %+v %v", plan, err)
	}
	c.send(Message{Type: MsgStarted, PID: 1234, Session: plan.Session})
	ev := e.waitEvent(t, events.GameReady).Data.(ReadyEvent)
	if ev.Reason != ReadyTimeout || ev.ID != plan.Session || ev.Detection == nil || ev.Detection.Error == "" {
		t.Fatalf("game.ready %+v", ev)
	}
	// A late report from the runner changes nothing and sends no event.
	c.send(Message{Type: MsgReady, Reason: ReadyFullscreen, Session: plan.Session})
	time.Sleep(50 * time.Millisecond)
	if s := e.m.Sessions(); len(s) != 1 || s[0].ReadyReason != ReadyTimeout {
		t.Fatalf("sessions %+v", s)
	}
	select {
	case ev := <-e.evs:
		if ev.Type == events.GameReady {
			t.Fatal("second game.ready")
		}
	default:
	}
	c.send(Message{Type: MsgEnded, Reason: "exited", Session: plan.Session})
	e.waitEvent(t, events.GameStopped)
}

func TestGameReadyNotSentAfterTheEnd(t *testing.T) {
	e := newEnvWith(t, func(m *Manager) { m.ReadyTimeout, m.readyGrace = 80*time.Millisecond, 20*time.Millisecond })
	r := fastRunner(&fakeFinder{})
	r.display = &fakeDisplay{}
	// The game exits at once, before anything is shown.
	if res := wait(t, e.launch(context.Background(), "emu", "short", r)); res.err != nil {
		t.Fatal(res.err)
	}
	e.waitEvent(t, events.GameStopped)
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case ev := <-e.evs:
			if ev.Type == events.GameReady {
				t.Fatal("game.ready after game.stopped")
			}
		case <-deadline:
			return
		}
	}
}

func TestGameReadyUnknownReason(t *testing.T) {
	e := newEnv(t)
	nc, err := net.Dial("unix", e.client.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	c := newConn(nc)
	c.send(Message{Type: MsgLaunch, Provider: "emu", ID: "long"})
	plan, _ := c.recv()
	c.send(Message{Type: MsgStarted, PID: 1, Session: plan.Session})
	c.send(Message{Type: MsgReady, Reason: "bogus", Session: plan.Session})
	if ev := e.waitEvent(t, events.GameReady).Data.(ReadyEvent); ev.Reason != ReadyTimeout {
		t.Fatalf("reason %q", ev.Reason)
	}
	c.send(Message{Type: MsgEnded, Reason: "exited", Session: plan.Session})
}
