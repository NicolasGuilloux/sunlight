//go:build !windows

package session

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// steamLogs writes a console log (with an old launch, which must not count)
// and a connection log ending in state.
func steamLogs(t *testing.T, state string) (console, conn string) {
	t.Helper()
	dir := t.TempDir()
	console, conn = filepath.Join(dir, "console_log.txt"), filepath.Join(dir, "connection_log.txt")
	os.WriteFile(console, []byte("[2026-11-30 15:57:53] ExecuteSteamURL: \"steam://rungameid/1030300\"\n"+
		"[2026-11-30 15:57:54] GameAction [AppID 1030300, ActionID 1] : LaunchApp changed task to Completed with \"\"\n"), 0o644)
	os.WriteFile(conn, []byte("[2026-11-30 14:39:36] [Logged On, 4, 7] [U:1:32506863] RecvMsgClientLogOnResponse() : processing complete\n"+state), 0o644)
	return console, conn
}

func ackPlan(console, conn string, command ...string) provider.LaunchPlan {
	if len(command) == 0 {
		command = []string{"true"}
	}
	return provider.LaunchPlan{Provider: "steam", GameID: "ack", Name: "Hollow Knight Silksong", Command: command,
		Watch: provider.Watch{Kind: provider.WatchSteam, SteamAppID: 1030300, StartTimeout: 5,
			AckLog: console, ConnectionLog: conn, AckTimeout: 1}}
}

// The client takes no command any more (Mewenn, 2026-11-30): the launch
// fails after AckTimeout, not after StartTimeout, and says why.
func TestSteamDoesNotTakeTheCommand(t *testing.T) {
	for _, tc := range []struct {
		name, state, code, fr string
	}{
		{"not responding", "[2026-11-30 16:39:37] CClientJobGetClientUpdateHosts: cached version not expired\n",
			CodeSteamNoResponse, "Steam n'a pas lancé le jeu : le client Steam ne répond plus aux commandes."},
		{"logged off", "[2026-11-30 16:12:11] [Logged Off, 0, 0] [U:1:0] Log session ended\n" +
			"[2026-11-30 16:39:37] CClientJobGetClientUpdateHosts: cached version not expired\n",
			CodeSteamLoggedOff, "Steam n'a pas lancé le jeu : le client Steam est déconnecté de son compte."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			console, conn := steamLogs(t, tc.state)
			plan := ackPlan(console, conn)
			e.plan.steam = &plan
			start := time.Now()
			r := wait(t, e.launch(context.Background(), "steam", "ack", fastRunner(&fakeFinder{})))
			var ae *AckError
			if !errors.As(r.err, &ae) || ae.Code != tc.code || !errors.Is(r.err, ErrNotAcknowledged) {
				t.Fatalf("want %s, got %+v", tc.code, r)
			}
			if took := time.Since(start); took > 4*time.Second {
				t.Errorf("failed after %s, want about the ack timeout", took)
			}
			s := e.waitEvent(t, events.GameStopped).Data.(Session)
			if s.EndReason != "failed" || s.ErrorCode != tc.code {
				t.Fatalf("session %+v", s)
			}
			if got := s.Localized(i18n.French).Error; !strings.HasPrefix(got, tc.fr) {
				t.Errorf("french error %q", got)
			}
			if got := s.Localized(i18n.English).Error; !strings.HasPrefix(got, "Steam did not start the game") {
				t.Errorf("english error %q", got)
			}
		})
	}
}

// A client that logs the command is acknowledged: the launch then waits for
// the game as before (StartTimeout).
func TestSteamTakesTheCommand(t *testing.T) {
	console, conn := steamLogs(t, "")
	plan := ackPlan(console, conn, "sh", "-c",
		`printf '[2026-11-30 17:00:00] ExecuteSteamURL: "steam://rungameid/1030300"\n' >> '`+console+`'`)
	plan.Watch.StartTimeout = 2
	r := fastRunner(&fakeFinder{})
	start := time.Now()
	_, err := r.Run(plan, nil, nil)
	if !errors.Is(err, ErrStartTimeout) {
		t.Fatalf("want start timeout, got %v", err)
	}
	if took := time.Since(start); took < 1500*time.Millisecond {
		t.Errorf("gave up after %s, before the start timeout", took)
	}
	if code, _ := endCode(err); code != CodeStartTimeout {
		t.Errorf("code %q", code)
	}
}

// The game showing up is an acknowledgement too, and no log means no check.
func TestSteamAckGameOrNoLog(t *testing.T) {
	console, conn := steamLogs(t, "")
	f := &fakeFinder{}
	plan := ackPlan(console, conn)
	go func() { time.Sleep(200 * time.Millisecond); f.set(true) }()
	stop := make(chan struct{})
	go func() { time.Sleep(1500 * time.Millisecond); close(stop) }()
	if res, err := fastRunner(f).Run(plan, nil, stop); err != nil || res.Reason != "stopped" {
		t.Fatalf("game seen: %+v %v", res, err)
	}

	plan = ackPlan(filepath.Join(t.TempDir(), "missing.txt"), conn)
	plan.Watch.StartTimeout = 2
	if _, err := fastRunner(&fakeFinder{}).Run(plan, nil, nil); !errors.Is(err, ErrStartTimeout) {
		t.Fatalf("no log: want start timeout, got %v", err)
	}
}

func TestAckWatchLines(t *testing.T) {
	console, _ := steamLogs(t, "")
	a := newAckWatch(provider.Watch{AckLog: console, AckTimeout: 1, SteamAppID: 1030300})
	if a == nil || a.seen() {
		t.Fatal("old lines counted")
	}
	add := func(s string) {
		f, _ := os.OpenFile(console, os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString(s)
		f.Close()
	}
	add("[2026-11-30 16:40:00] Controller 0 connected\n[2026-11-30 16:40:01] GameAction [AppID 10303001, ActionID 1]\n")
	if a.seen() {
		t.Error("other app counted")
	}
	add("[2026-11-30 16:40:02] GameAction [AppID 1030")
	if a.seen() {
		t.Error("incomplete line counted")
	}
	add("300, ActionID 2] : LaunchApp changed task to None\n")
	if !a.seen() {
		t.Error("line split across reads missed")
	}
	// The client restarted: a new, shorter log.
	os.WriteFile(console, []byte("[2026-11-30 17:00:00] ExecuteSteamURL: \"steam://rungameid/1\"\n"), 0o644)
	if !a.seen() {
		t.Error("new log missed")
	}
	if newAckWatch(provider.Watch{AckLog: console}) != nil || newAckWatch(provider.Watch{AckLog: console + ".x", AckTimeout: 1}) != nil {
		t.Error("check without timeout or log")
	}
}

// Spacewar on Mewenn (2026-11-30): Steam took the command, then waited for
// its EULA on the PC. The session reports it as attention (game.attention),
// never looks ready, and fails at the start timeout with
// steam_waiting_user; game.stopped carries the final state "ended".
func TestSteamWaitsForTheEula(t *testing.T) {
	origDelay := AttentionDelay
	AttentionDelay = 100 * time.Millisecond
	t.Cleanup(func() { AttentionDelay = origDelay })
	e := newEnvWith(t, func(m *Manager) { m.ReadyTimeout = 500 * time.Millisecond; m.readyGrace = 100 * time.Millisecond })
	console, conn := steamLogs(t, "")
	plan := ackPlan(console, conn, "sh", "-c", `printf '%s\n' \
'[2026-11-30 19:55:42] ExecuteSteamURL: "steam://rungameid/1030300"' \
'[2026-11-30 19:55:42] GameAction [AppID 1030300, ActionID 1] : LaunchApp changed task to ShowInterstitials with ""' \
'[2026-11-30 19:55:42] GameAction [AppID 1030300, ActionID 1] : LaunchApp waiting for user response to ShowInterstitials ""' \
'[2026-11-30 19:55:42] GameAction [AppID 1030300, ActionID 1] : LaunchApp continues with user response "ShowInterstitials"' \
'[2026-11-30 19:55:42] GameAction [AppID 1030300, ActionID 1] : LaunchApp changed task to ShowEula with ""' \
'[2026-11-30 19:55:42] GameAction [AppID 1030300, ActionID 1] : LaunchApp waiting for user response to ShowEula ""' >> '`+console+`'`)
	plan.Watch.StartTimeout = 2
	e.plan.steam = &plan
	done := e.launch(context.Background(), "steam", "ack", fastRunner(&fakeFinder{}))

	s := e.waitEvent(t, events.GameAttention).Data.(Session)
	if s.AttentionCode != CodeSteamWaitingUser || s.AttentionDetail != "ShowEula" || s.State != StateStarting {
		t.Fatalf("attention %+v", s)
	}
	if got := s.Localized(i18n.French).Attention; got != "Steam attend l'acceptation du contrat de licence du jeu sur le PC : affichez le stream pour répondre." {
		t.Errorf("french attention %q", got)
	}
	if got := LocalizedList(e.m.Sessions(), i18n.English)[0].Attention; !strings.HasPrefix(got, "Steam waits for the acceptance of the game's license agreement") {
		t.Errorf("english attention in the list %q", got)
	}

	r := wait(t, done)
	var we *WaitingError
	if !errors.As(r.err, &we) || we.Task != "ShowEula" || !errors.Is(r.err, ErrStartTimeout) {
		t.Fatalf("want a waiting error, got %+v", r)
	}
	s = e.waitEvent(t, events.GameStopped).Data.(Session)
	if s.State != StateEnded || s.EndReason != "failed" || s.ErrorCode != CodeSteamWaitingUser || s.Ready || s.AttentionCode != "" {
		t.Fatalf("ended session %+v", s)
	}
	if got := s.Localized(i18n.French).Error; got != "Steam n'a pas lancé le jeu : il attendait l'acceptation du contrat de licence du jeu sur le PC." {
		t.Errorf("french error %q", got)
	}
}

// A game that starts after the ready deadline gets ReadyAfterStart from
// its start, also from the server's fallback timer (runner silent).
func TestReadyDeadlineBeforeStartOnTheServer(t *testing.T) {
	orig := ReadyAfterStart
	ReadyAfterStart = 100 * time.Millisecond
	t.Cleanup(func() { ReadyAfterStart = orig })
	e := newEnvWith(t, func(m *Manager) { m.ReadyTimeout = 100 * time.Millisecond; m.readyGrace = 50 * time.Millisecond })
	nc, err := net.Dial("unix", e.client.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	c := newConn(nc)
	c.send(Message{Type: MsgLaunch, Provider: "steam", ID: "570"})
	plan, _ := c.recv()
	// The runner reports the timeout while the game is still starting.
	c.send(Message{Type: MsgReady, Reason: ReadyTimeout, Session: plan.Session})
	time.Sleep(300 * time.Millisecond) // past the server's own timer too
	if ss := e.m.Sessions(); len(ss) != 1 || ss[0].Ready || ss[0].State != StateStarting {
		t.Fatalf("sessions %+v", ss)
	}
	c.send(Message{Type: MsgStarted, PID: 1, Session: plan.Session})
	start := time.Now()
	ev := e.waitEvent(t, events.GameReady).Data.(ReadyEvent)
	if ev.Reason != ReadyTimeout || ev.State != StateRunning {
		t.Fatalf("ready %+v", ev)
	}
	if took := time.Since(start); took < 100*time.Millisecond {
		t.Errorf("ready %s after the start, want ReadyAfterStart", took)
	}
	c.send(Message{Type: MsgEnded, Reason: "exited", Session: plan.Session})
}

func TestAckWatchWaiting(t *testing.T) {
	console, _ := steamLogs(t, "")
	a := newAckWatch(provider.Watch{AckLog: console, AckTimeout: 1, SteamAppID: 480})
	add := func(s string) {
		f, _ := os.OpenFile(console, os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString(s + "\n")
		f.Close()
	}
	t0 := time.Now()
	add(`[2026-11-30 19:55:42] GameAction [AppID 480, ActionID 1] : LaunchApp waiting for user response to CreatingProcess ""`)
	a.poll(t0)
	add(`[2026-11-30 19:55:42] GameAction [AppID 480, ActionID 1] : LaunchApp continues with user response "CreatingProcess"`)
	a.poll(t0.Add(time.Millisecond))
	if got := a.waitingFor(0, t0.Add(time.Hour)); got != "" {
		t.Errorf("answered step still waiting: %q", got)
	}
	add(`[2026-11-30 19:55:42] GameAction [AppID 4800, ActionID 1] : LaunchApp waiting for user response to ShowEula ""`)
	a.poll(t0)
	if a.waiting != "" {
		t.Errorf("other app's step taken: %q", a.waiting)
	}
	add(`[2026-11-30 19:55:42] GameAction [AppID 480, ActionID 1] : LaunchApp waiting for user response to ShowEula ""`)
	a.poll(t0)
	if got := a.waitingFor(3*time.Second, t0.Add(time.Second)); got != "" {
		t.Errorf("reported before the delay: %q", got)
	}
	if got := a.waitingFor(3*time.Second, t0.Add(3*time.Second)); got != "ShowEula" {
		t.Errorf("waiting %q", got)
	}
	add(`[2026-11-30 19:56:42] GameAction [AppID 480, ActionID 1] : LaunchApp changed task to CreatingProcess with ""`)
	a.poll(t0.Add(time.Minute))
	if a.waiting != "" {
		t.Errorf("still waiting after the next step: %q", a.waiting)
	}
}

// eulaPlan: a Steam launch whose first command makes Steam wait on the
// EULA (as Spacewar on Mewenn, 2026-11-30) and whose later commands only
// count themselves in dir/count.
func eulaPlan(t *testing.T) (plan provider.LaunchPlan, cfg string, runs func() string) {
	t.Helper()
	console, conn := steamLogs(t, "")
	dir := t.TempDir()
	cfg, count := filepath.Join(dir, "localconfig.vdf"), filepath.Join(dir, "count")
	os.WriteFile(cfg, []byte("\"480\"\n{\n\t\"480_eula_0\"\t\t\"0\"\n}\n\"1030300\"\n{\n\t\"LastPlayed\"\t\t\"1\"\n}\n"), 0o644)
	plan = ackPlan(console, conn, "sh", "-c", `n=$(cat '`+count+`' 2>/dev/null || echo 0); n=$((n+1)); echo $n > '`+count+`'
[ $n = 1 ] && printf '%s\n' \
'[2026-11-30 21:00:14] ExecuteSteamURL: "steam://rungameid/1030300"' \
'[2026-11-30 21:00:15] GameAction [AppID 1030300, ActionID 2] : LaunchApp changed task to ShowEula with ""' \
'[2026-11-30 21:00:15] GameAction [AppID 1030300, ActionID 2] : LaunchApp waiting for user response to ShowEula ""' >> '`+console+`'
true`)
	plan.Watch.EulaConfig = cfg
	plan.Watch.StartTimeout = 5
	return plan, cfg, func() string { b, _ := os.ReadFile(count); return strings.TrimSpace(string(b)) }
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// Steam does not resume a launch that waited on the EULA once the user
// accepts it (Mewenn, 2026-11-30: nothing logged after the acceptance, the
// key written to localconfig.vdf): the runner sends the launch again as
// soon as the key shows up, and clears the attention.
func TestSteamResendsAfterTheEula(t *testing.T) {
	orig := AttentionDelay
	AttentionDelay = 50 * time.Millisecond
	t.Cleanup(func() { AttentionDelay = orig })
	plan, cfg, runs := eulaPlan(t)
	f := &fakeFinder{}
	r := fastRunner(f)
	var mu sync.Mutex
	var att []string
	r.attention = func(code, detail string) { mu.Lock(); att = append(att, detail); mu.Unlock() }
	attention := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), att...) }
	started, stop := make(chan int, 1), make(chan struct{})
	done := make(chan error, 1)
	go func() { _, err := r.Run(plan, func(pid int) { started <- pid }, stop); done <- err }()

	waitFor(t, "the attention", func() bool { return len(attention()) == 1 })
	if got := attention(); got[0] != "ShowEula" {
		t.Fatalf("attention %q", got)
	}
	// Steam rewrites the file for other reasons: no key of the app, no resend.
	os.WriteFile(cfg, []byte("\"480\"\n{\n\t\"480_eula_0\"\t\t\"0\"\n}\n\"1030300\"\n{\n\t\"LastPlayed\"\t\t\"2\"\n\t\"Playtime\"\t\t\"3\"\n}\n"), 0o644)
	time.Sleep(200 * time.Millisecond)
	if n := runs(); n != "1" {
		t.Fatalf("sent %s times before the acceptance", n)
	}
	os.WriteFile(cfg, []byte("\"480\"\n{\n\t\"480_eula_0\"\t\t\"0\"\n}\n\"1030300\"\n{\n\t\"LastPlayed\"\t\t\"2\"\n\t\"1030300_eula_0\"\t\t\"0\"\n}\n"), 0o644)
	waitFor(t, "the second launch", func() bool { return runs() == "2" })
	waitFor(t, "the attention cleared", func() bool { return len(attention()) == 2 })
	if got := attention(); got[1] != "" {
		t.Fatalf("attention %q", got)
	}
	f.set(true)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("game not started")
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := runs(); n != "2" {
		t.Errorf("sent %s times, want 2", n)
	}
}

// When Steam logs the end of the wait but then nothing about the app and
// no game shows up, the launch is sent again after ResendQuiet, once.
func TestSteamResendsAfterASilentAnswer(t *testing.T) {
	origDelay, origQuiet := AttentionDelay, ResendQuiet
	AttentionDelay, ResendQuiet = 50*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { AttentionDelay, ResendQuiet = origDelay, origQuiet })
	plan, _, runs := eulaPlan(t)
	plan.Watch.StartTimeout = 2
	r := fastRunner(&fakeFinder{})
	var mu sync.Mutex
	var att []string
	r.attention = func(code, detail string) { mu.Lock(); att = append(att, detail); mu.Unlock() }
	done := make(chan error, 1)
	start := time.Now()
	go func() { _, err := r.Run(plan, nil, nil); done <- err }()
	waitFor(t, "the attention", func() bool { mu.Lock(); defer mu.Unlock(); return len(att) == 1 })
	f, _ := os.OpenFile(plan.Watch.AckLog, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`[2026-11-30 21:00:40] GameAction [AppID 1030300, ActionID 2] : LaunchApp continues with user response "ShowEula"` + "\n")
	f.Close()
	waitFor(t, "the second launch", func() bool { return runs() == "2" })
	err := <-done
	if !errors.Is(err, ErrStartTimeout) {
		t.Fatalf("want a start timeout, got %v", err)
	}
	if code, _ := endCode(err); code != CodeStartTimeout {
		t.Errorf("code %q, want the plain start timeout", code)
	}
	if took := time.Since(start); took < 2200*time.Millisecond {
		t.Errorf("gave up after %s: the second launch gets a new start timeout", took)
	}
	if n := runs(); n != "2" {
		t.Errorf("sent %s times, want 2", n)
	}
}
