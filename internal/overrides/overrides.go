// Package overrides keeps what the user chose for a game from the web UI:
// the SteamGridDB and IGDB games its artwork and metadata come from, and
// images that replace the automatic ones. It works for every provider
// (Steam included) and lives on the PC, so every client sees the same.
package overrides

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

type stored struct {
	provider.Override
	// Ready replaces the ready detection of the game (any provider).
	Ready     *provider.ReadyConfig `json:"ready,omitempty"`
	UpdatedAt time.Time             `json:"updated_at"`
}

func (s stored) empty() bool { return s.Override.Empty() && s.Ready == nil }

type file struct {
	Version int               `json:"version"`
	Games   map[string]stored `json:"games"`
}

// Store keeps the overrides in a JSON file.
type Store struct {
	path string
	mu   sync.Mutex
	data file
	now  func() time.Time
}

func key(providerID, id string) string { return providerID + "/" + id }

// Open loads the overrides at path; a missing file means none.
func Open(path string) (*Store, error) {
	s := &Store{path: path, data: file{Version: 1, Games: map[string]stored{}}, now: time.Now}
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
		s.data.Games = map[string]stored{}
	}
	return s, nil
}

// Override implements provider.OverrideView.
func (s *Store) Override(providerID, id string) provider.Override {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Games[key(providerID, id)].Override
}

// Validate checks an override: positive ids, images as https URLs, or
// files the provider itself gives for the game (own).
func Validate(o provider.Override, own provider.Artwork) error {
	if o.SteamGridDBID < 0 {
		return errors.New("steamgriddb_id must be positive")
	}
	allowed := map[string]bool{}
	for _, k := range provider.ArtworkKinds {
		if v := own.Get(k); v != "" {
			allowed[v] = true
		}
	}
	for _, k := range provider.ArtworkKinds {
		v := o.Artwork.Get(k)
		if v == "" || strings.HasPrefix(v, "https://") || allowed[v] {
			continue
		}
		return fmt.Errorf("artwork %s: want an https URL or an image of the game", k)
	}
	return nil
}

// Set replaces the media override of a game (its ready configuration is
// kept); an empty one removes it.
func (s *Store) Set(providerID, id string, o provider.Override) error {
	return s.update(providerID, id, func(st *stored) { st.Override = o })
}

// Ready implements provider.ReadyView: the ready configuration chosen for
// a game, nil when none.
func (s *Store) Ready(providerID, id string) *provider.ReadyConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.data.Games[key(providerID, id)].Ready; c != nil {
		cp := *c
		cp.Probes = append([]provider.ReadyProbe(nil), c.Probes...)
		return &cp
	}
	return nil
}

// SetReady replaces the ready configuration of a game (its media override
// is kept); nil removes it.
func (s *Store) SetReady(providerID, id string, c *provider.ReadyConfig) error {
	if c != nil && c.Empty() {
		c = nil
	}
	return s.update(providerID, id, func(st *stored) { st.Ready = c })
}

func (s *Store) update(providerID, id string, change func(*stored)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(providerID, id)
	st := s.data.Games[k]
	change(&st)
	if st.empty() {
		delete(s.data.Games, k)
	} else {
		st.UpdatedAt = s.now().UTC()
		s.data.Games[k] = st
	}
	return s.save()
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
