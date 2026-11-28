package activity

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/session"
)

var t0 = time.Date(2026, 11, 28, 20, 0, 0, 0, time.UTC)

func entry(id string, start time.Time, d time.Duration, reason string) Entry {
	return Entry{Provider: "steam", GameID: id, Name: "Game " + id, StartedAt: start, EndedAt: start.Add(d), EndReason: reason}
}

func TestRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "activity.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Record(entry("570", t0, 10*time.Second, "exited")); ok {
		t.Error("a 10 s session counted")
	}
	if _, ok, _ := s.Record(entry("570", t0, time.Hour, "failed")); ok {
		t.Error("a failed session counted")
	}
	if _, ok, _ := s.Record(entry("570", t0, time.Hour, "superseded")); ok {
		t.Error("a superseded orphan counted")
	}
	a, ok, err := s.Record(entry("570", t0, time.Hour, "exited"))
	if !ok || err != nil || a.Sessions != 1 || a.TotalSeconds != 3600 || a.LastSessionSeconds != 3600 || !a.LastPlayed.Equal(t0.Add(time.Hour)) {
		t.Fatalf("first session: %+v %v %v", a, ok, err)
	}
	a, _, _ = s.Record(entry("570", t0.Add(2*time.Hour), 30*time.Minute, "stopped"))
	if a.Sessions != 2 || a.TotalSeconds != 5400 || a.LastSessionSeconds != 1800 {
		t.Errorf("second session: %+v", a)
	}
	s.Record(entry("620", t0.Add(3*time.Hour), time.Minute, "exited"))

	// Persisted.
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := s.Activity("steam", "570"); !ok || a.Sessions != 2 {
		t.Errorf("after reopen: %+v %v", a, ok)
	}
	if _, ok := s.Activity("steam", "999"); ok {
		t.Error("activity for a game never played")
	}
	rec := s.Recent("", "", 0)
	if len(rec) != 3 || rec[0].GameID != "620" || rec[1].Seconds != 1800 {
		t.Errorf("recent %+v", rec)
	}
	if rec := s.Recent("steam", "570", 1); len(rec) != 1 || rec[0].GameID != "570" || rec[0].EndReason != "stopped" {
		t.Errorf("recent of one game %+v", rec)
	}
	if rec := s.Recent("emu", "", 0); len(rec) != 0 {
		t.Errorf("recent of another provider %+v", rec)
	}
}

func TestRecentIsCapped(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "activity.json"))
	for i := 0; i < MaxRecent+5; i++ {
		s.Record(entry("570", t0.Add(time.Duration(i)*time.Hour), time.Minute, "exited"))
	}
	if n := len(s.Recent("", "", 0)); n != MaxRecent {
		t.Errorf("%d sessions kept", n)
	}
	if a, _ := s.Activity("steam", "570"); a.Sessions != MaxRecent+5 {
		t.Errorf("totals must keep every session: %+v", a)
	}
}

func TestOnEnd(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "activity.json"))
	b := events.NewBroker()
	evs, stop := b.Subscribe(4)
	defer stop()
	hook := s.OnEnd(b, slog.New(slog.NewTextHandler(io.Discard, nil)))
	end := t0.Add(45 * time.Minute)
	hook(session.Session{ID: "s1", Provider: "steam", GameID: "570", Name: "Dota 2", StartedAt: t0, EndedAt: &end,
		EndReason: "exited", Stream: provider.SunshineEnv{Width: 1920, Height: 1080, Vars: map[string]string{"X": "y"}}})
	short := t0.Add(5 * time.Second)
	hook(session.Session{ID: "s2", Provider: "steam", GameID: "570", StartedAt: t0, EndedAt: &short, EndReason: "exited"})
	select {
	case ev := <-evs:
		c := ev.Data.(Change)
		if ev.Type != events.ActivityUpdated || c.ID != "570" || c.Activity.TotalSeconds != 2700 || c.Session.Seconds != 2700 ||
			c.Session.SessionID != "s1" || c.Session.Stream.Width != 1920 || c.Session.Stream.Vars != nil {
			t.Errorf("event %+v", ev)
		}
	default:
		t.Fatal("no activity.updated")
	}
	select {
	case ev := <-evs:
		t.Errorf("event for a short session: %+v", ev)
	default:
	}
}
