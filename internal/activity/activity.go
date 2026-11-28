// Package activity records the play history of games started through
// `sunlight launch`: when each game was last played, for how long, how many
// times, and the recent sessions. Steam has its own play time; this history
// covers every provider, and every client of the same PC sees the same one.
package activity

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/session"
)

// MinSession is the shortest session counted as played: a launch that
// failed or was cancelled at once is not a play.
const MinSession = 30 * time.Second

// MaxRecent is the number of sessions kept in the history.
const MaxRecent = 200

// Entry is one finished session.
type Entry struct {
	SessionID string               `json:"session_id"`
	Provider  string               `json:"provider"`
	GameID    string               `json:"game_id"`
	Name      string               `json:"name"`
	StartedAt time.Time            `json:"started_at"`
	EndedAt   time.Time            `json:"ended_at"`
	Seconds   int64                `json:"seconds"`
	EndReason string               `json:"end_reason"` // exited, stopped
	Stream    provider.SunshineEnv `json:"stream,omitzero"`
}

type file struct {
	Version int                          `json:"version"`
	Games   map[string]provider.Activity `json:"games"`
	Recent  []Entry                      `json:"recent"`
}

// Store keeps the history in a JSON file.
type Store struct {
	path string
	mu   sync.Mutex
	data file
}

func key(providerID, id string) string { return providerID + "/" + id }

// Open loads the history at path; a missing file is an empty history.
func Open(path string) (*Store, error) {
	s := &Store{path: path, data: file{Version: 1, Games: map[string]provider.Activity{}}}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, err
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if s.data.Games == nil {
		s.data.Games = map[string]provider.Activity{}
	}
	return s, nil
}

// Counts reports whether a finished session counts as played.
func Counts(reason string, started, ended time.Time) bool {
	return (reason == "exited" || reason == "stopped") && ended.Sub(started) >= MinSession
}

// Record adds a finished session. It returns the game's updated activity,
// and false when the session does not count (too short, failed).
func (s *Store) Record(e Entry) (provider.Activity, bool, error) {
	if !Counts(e.EndReason, e.StartedAt, e.EndedAt) {
		return provider.Activity{}, false, nil
	}
	e.Seconds = int64(e.EndedAt.Sub(e.StartedAt).Seconds())
	e.Stream.Vars = nil
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(e.Provider, e.GameID)
	a := s.data.Games[k]
	if e.EndedAt.After(a.LastPlayed) {
		a.LastPlayed, a.LastSessionSeconds = e.EndedAt.UTC(), e.Seconds
	}
	a.TotalSeconds += e.Seconds
	a.Sessions++
	s.data.Games[k] = a
	s.data.Recent = append([]Entry{e}, s.data.Recent...)
	if len(s.data.Recent) > MaxRecent {
		s.data.Recent = s.data.Recent[:MaxRecent]
	}
	return a, true, s.save()
}

// Activity implements provider.ActivityView.
func (s *Store) Activity(providerID, id string) (provider.Activity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Games[key(providerID, id)]
	return a, ok
}

// Recent returns the most recent sessions, newest first, optionally of one
// provider (and one game), at most limit (0: all kept).
func (s *Store) Recent(providerID, id string, limit int) []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Entry{}
	for _, e := range s.data.Recent {
		if (providerID != "" && e.Provider != providerID) || (id != "" && e.GameID != id) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) == limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].EndedAt.After(out[j].EndedAt) })
	return out
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Change is the payload of events.ActivityUpdated.
type Change struct {
	events.GameRef
	Activity provider.Activity `json:"activity"`
	Session  Entry             `json:"session"`
}

// FromSession converts an ended session.
func FromSession(s session.Session) Entry {
	e := Entry{SessionID: s.ID, Provider: s.Provider, GameID: s.GameID, Name: s.Name,
		StartedAt: s.StartedAt, EndReason: s.EndReason, Stream: s.Stream}
	if s.EndedAt != nil {
		e.EndedAt = *s.EndedAt
	}
	e.Seconds = int64(e.EndedAt.Sub(e.StartedAt).Seconds())
	e.Stream.Vars = nil
	return e
}

// OnEnd returns a session.Manager.OnEnd hook that records sessions and
// publishes events.ActivityUpdated for those that count.
func (s *Store) OnEnd(b *events.Broker, log *slog.Logger) func(session.Session) {
	return func(ss session.Session) {
		e := FromSession(ss)
		a, ok, err := s.Record(e)
		if err != nil {
			log.Warn("play history", "err", err)
		}
		if !ok {
			return
		}
		b.Publish(events.ActivityUpdated, Change{
			GameRef:  events.GameRef{Provider: e.Provider, ID: e.GameID, Name: e.Name},
			Activity: a, Session: e,
		})
	}
}
