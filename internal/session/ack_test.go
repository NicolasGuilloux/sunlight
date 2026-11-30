//go:build !windows

package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	if endCode(err) != CodeStartTimeout {
		t.Errorf("code %q", endCode(err))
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
