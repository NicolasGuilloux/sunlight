package sunshine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
)

const stuckLine = "Error: Property tree is empty. Probably, control flow got interrupted by an unexpected C++ exception. This is a bug in Sunshine. Moonlight-qt will report Malformed XML (missing root element)."

func logLine(t time.Time, msg string) string {
	return "[" + t.Format("2006-01-02 15:04:05.000") + "]: " + msg + "\n"
}

type fakeRestarter struct {
	calls atomic.Int32
	err   error
	gate  chan struct{}
}

func (f *fakeRestarter) String() string { return "fake" }
func (f *fakeRestarter) Restart(context.Context) error {
	f.calls.Add(1)
	if f.gate != nil {
		<-f.gate
	}
	return f.err
}

type healthEnv struct {
	h       *Health
	dir     string
	clock   atomic.Int64
	now     time.Time    // the clock when the env was made
	probe   atomic.Value // probeResult
	apps    atomic.Value // []string
	appsErr atomic.Value // error wrapper
	broker  *events.Broker
	evs     <-chan events.Event
}

func newHealthEnv(t *testing.T) *healthEnv {
	t.Helper()
	fakeSockets(t, idleTable(), nil) // Sunshine's listeners visible, no stream
	e := &healthEnv{dir: t.TempDir(), now: time.Date(2026, 11, 30, 15, 52, 0, 0, time.Local), broker: events.NewBroker()}
	e.clock.Store(e.now.UnixNano())
	ch, cancel := e.broker.Subscribe(32)
	t.Cleanup(cancel)
	e.evs = ch
	e.probe.Store(probeResult{answered: true, valid: true, gameKnown: true, currentGame: "0"})
	e.apps.Store([]string(nil))
	e.appsErr.Store([1]error{})
	e.h = &Health{ConfigDir: e.dir, Restarter: &fakeRestarter{}, Events: e.broker,
		now:      func() time.Time { return time.Unix(0, e.clock.Load()) },
		probe:    func(context.Context, int) probeResult { return e.probe.Load().(probeResult) },
		children: func(int) ([]string, error) { return e.apps.Load().([]string), e.appsErr.Load().([1]error)[0] },
	}
	return e
}

func (e *healthEnv) writeLog(t *testing.T, lines ...string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, "sunshine.log"), []byte(strings.Join(lines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *healthEnv) event(t *testing.T, typ string) events.Event {
	t.Helper()
	timeout := time.After(3 * time.Second)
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

func TestHealthLogDetection(t *testing.T) {
	e := newHealthEnv(t)
	ctx := context.Background()
	at := e.now.Add(-2 * time.Minute)
	e.writeLog(t,
		logLine(at.Add(-time.Hour), "Info: CLIENT CONNECTED"),
		logLine(at, "Info: Display device configuration is disabled."),
		logLine(at, stuckLine))
	st := e.h.Refresh(ctx)
	if st.State != StateUnhealthy || st.ReasonCode != "internal_error" || st.LastErrorAt == nil || !st.LastErrorAt.Equal(at) || !st.CanRestart {
		t.Fatalf("stuck: %+v", st)
	}
	if fr := st.Localized("fr").Reason; fr != "Sunshine est bloqué sur une erreur interne (depuis 15:50) : le lancement d'un jeu échoue tant qu'il n'a pas redémarré." {
		t.Errorf("french reason %q", fr)
	}
	if ev := e.event(t, events.SunshineStatus); ev.Data.(Status).State != StateUnhealthy {
		t.Errorf("event %+v", ev)
	}

	// A stream started after the error: Sunshine works again.
	e.writeLog(t, logLine(at, stuckLine), logLine(at.Add(time.Minute), "Info: New streaming session started [active sessions: 1]"))
	if st := e.h.Refresh(ctx); st.State != StateOK || st.ReasonCode != "ok" || st.LastErrorAt != nil {
		t.Errorf("after a stream: %+v", st)
	}
	// An old error does not count any more.
	e.writeLog(t, logLine(e.now.Add(-time.Hour), stuckLine))
	if st := e.h.Refresh(ctx); st.State != StateOK {
		t.Errorf("old error: %+v", st)
	}
	// Errors before Sunlight restarted Sunshine do not count either.
	e.writeLog(t, logLine(at, stuckLine))
	e.h.restartedAt = at.Add(time.Second)
	if st := e.h.Refresh(ctx); st.State != StateOK {
		t.Errorf("error before the restart: %+v", st)
	}
	// No log at all: fine.
	os.Remove(filepath.Join(e.dir, "sunshine.log"))
	if st := e.h.Refresh(ctx); st.State != StateOK {
		t.Errorf("no log: %+v", st)
	}
}

func TestHealthProbeStates(t *testing.T) {
	e := newHealthEnv(t)
	ctx := context.Background()
	e.probe.Store(probeResult{})
	if st := e.h.Refresh(ctx); st.State != StateDown || st.ReasonCode != "not_answering" || st.Reason != "" || st.Localized("en").Reason != "Sunshine does not answer (port 47989)." {
		t.Errorf("down: %+v", st)
	}
	e.probe.Store(probeResult{answered: true})
	if st := e.h.Refresh(ctx); st.State != StateUnhealthy || st.ReasonCode != "bad_answer" {
		t.Errorf("bad answer: %+v", st)
	}
	// No restart method.
	e.probe.Store(probeResult{answered: true, valid: true})
	e.h.Restarter = nil
	if st := e.h.Refresh(ctx); st.State != StateOK || st.CanRestart || st.BusyCode != "not_supported" {
		t.Errorf("no method: %+v", st)
	}
	if err := e.h.Restart(ctx); !errors.Is(err, ErrNotSupported) {
		t.Errorf("restart without a method: %v", err)
	}
}

func TestParseServerInfo(t *testing.T) {
	idle := parseServerInfo([]byte(`<?xml version="1.0" encoding="utf-8"?><root status_code="200"><hostname>Mewenn</hostname><currentgame>0</currentgame><state>SUNSHINE_SERVER_FREE</state></root>`))
	if !idle.answered || !idle.valid || !idle.gameKnown || idle.currentGame != "0" {
		t.Errorf("idle %+v", idle)
	}
	if busy := parseServerInfo([]byte(`<root status_code="200"><currentgame>1625485056</currentgame></root>`)); busy.currentGame != "1625485056" {
		t.Errorf("busy %+v", busy)
	}
	if bad := parseServerInfo([]byte("")); !bad.answered || bad.valid {
		t.Errorf("empty answer %+v", bad)
	}
	if old := parseServerInfo([]byte(`<root><hostname>x</hostname></root>`)); !old.valid || old.gameKnown {
		t.Errorf("no currentgame %+v", old)
	}
}

// Never restart while a client streams, a stream starts, Sunshine runs an
// app or Sunlight has a session; each with its code.
func TestHealthBusy(t *testing.T) {
	e := newHealthEnv(t)
	ctx := context.Background()
	check := func(name, code string) {
		t.Helper()
		st := e.h.Refresh(ctx)
		if st.CanRestart || st.BusyCode != code || st.BusyText.IsZero() {
			t.Errorf("%s: %+v", name, st)
		}
		var be *BusyError
		if err := e.h.Restart(ctx); !errors.As(err, &be) || be.Code != code {
			t.Errorf("%s: restart %v", name, err)
		}
	}
	tab := idleTable()
	tab.udp[DefaultPort+offVideo] = true
	fakeSockets(t, tab, nil)
	check("stream", "streaming")
	tab = idleTable()
	tab.established[DefaultPort+offRTSP] = true
	fakeSockets(t, tab, nil)
	check("rtsp", "stream_starting")
	fakeSockets(t, idleTable(), nil)

	e.apps.Store([]string{"/home/steamheadless/.local/bin/sunlight launch"})
	check("child app", "sunshine_app")
	if st := e.h.Refresh(ctx); !strings.Contains(st.Localized("fr").BusyReason, "Sunshine exécute une application (/home/steamheadless/.local/bin/sunlight launch)") {
		t.Errorf("french busy %q", st.Localized("fr").BusyReason)
	}
	e.apps.Store([]string(nil))
	e.probe.Store(probeResult{answered: true, valid: true, gameKnown: true, currentGame: "42"})
	check("currentgame", "sunshine_app")
	// Processes unreadable: /serverinfo decides; without it, refuse.
	e.appsErr.Store([1]error{errors.New("not visible")})
	e.probe.Store(probeResult{answered: true, valid: true, gameKnown: true, currentGame: "0"})
	if st := e.h.Refresh(ctx); !st.CanRestart {
		t.Errorf("serverinfo says idle: %+v", st)
	}
	e.probe.Store(probeResult{answered: true, valid: true})
	check("unknown", "sunshine_app_unknown")
	e.appsErr.Store([1]error{})

	e.h.Busy = func() i18n.Text { return i18n.New(i18n.BusyGameRunning, "Hades") }
	check("session", "game_running")
	e.h.Busy = nil
	if f := e.h.Restarter.(*fakeRestarter); f.calls.Load() != 0 {
		t.Fatalf("restarted while busy: %d", f.calls.Load())
	}
}

func TestHealthRestart(t *testing.T) {
	e := newHealthEnv(t)
	ctx := context.Background()
	at := e.now.Add(-time.Minute)
	e.writeLog(t, logLine(at, stuckLine))
	e.h.Refresh(ctx)
	e.event(t, events.SunshineStatus)

	f := &fakeRestarter{gate: make(chan struct{})}
	e.h.Restarter = f
	var down sync.Once
	if err := e.h.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	if ev := e.event(t, events.SunshineStatus); ev.Data.(Status).State != StateRestarting || ev.Data.(Status).CanRestart {
		t.Errorf("restarting event %+v", ev.Data)
	}
	if err := e.h.Restart(ctx); !errors.Is(err, ErrRestarting) {
		t.Errorf("second restart: %v", err)
	}
	if st := e.h.Refresh(ctx); st.State != StateRestarting || st.BusyCode != "restarting" {
		t.Errorf("status while restarting %+v", st)
	}
	down.Do(func() {
		e.writeLog(t) // Sunshine rewrites its log at start
		e.clock.Add(int64(5 * time.Second))
		close(f.gate)
	})
	if ev := e.event(t, events.SunshineRestarted); !ev.Data.(Restarted).OK {
		t.Errorf("restarted %+v", ev.Data)
	}
	if st := e.h.Refresh(ctx); st.State != StateOK || !st.CanRestart {
		t.Errorf("after the restart %+v", st)
	}

	// A failing restart is reported.
	e.h.Restarter = &fakeRestarter{err: errors.New("Access denied")}
	if err := e.h.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	if ev := e.event(t, events.SunshineRestarted); ev.Data.(Restarted).OK || !strings.Contains(ev.Data.(Restarted).Error, "Access denied") {
		t.Errorf("failed restart %+v", ev.Data)
	}
}

func TestNewRestarter(t *testing.T) {
	if r, why := NewRestarter("off"); r != nil || why == "" {
		t.Errorf("off: %v %q", r, why)
	}
	r, _ := NewRestarter("echo hi")
	if c, ok := r.(CommandRestarter); !ok || c.Cmd != "echo hi" {
		t.Errorf("command %v", r)
	}
}
