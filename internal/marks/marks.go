// Package marks keeps the marks users put on games from Moonshine or the
// web UI: favorite and hidden. They live on the PC, so every client of the
// same PC sees the same ones. A mark that was never set leaves the
// provider's own value (Steam's Favorites and Hidden collections).
package marks

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Mark is what is stored for a game; nil fields were never set.
type Mark struct {
	Favorite  *bool     `json:"favorite,omitempty"`
	Hidden    *bool     `json:"hidden,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type file struct {
	Version int             `json:"version"`
	Games   map[string]Mark `json:"games"`
}

// Store keeps the marks in a JSON file.
type Store struct {
	path string
	mu   sync.Mutex
	data file
	now  func() time.Time
}

func key(providerID, id string) string { return providerID + "/" + id }

// Open loads the marks at path; a missing file means no marks.
func Open(path string) (*Store, error) {
	s := &Store{path: path, data: file{Version: 1, Games: map[string]Mark{}}, now: time.Now}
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
		s.data.Games = map[string]Mark{}
	}
	return s, nil
}

// Marks implements provider.MarkView.
func (s *Store) Marks(providerID, id string) (favorite, hidden *bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.data.Games[key(providerID, id)]
	return m.Favorite, m.Hidden
}

// Set changes the marks of a game; a nil argument keeps the current value.
func (s *Store) Set(providerID, id string, favorite, hidden *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(providerID, id)
	m := s.data.Games[k]
	if favorite != nil {
		v := *favorite
		m.Favorite = &v
	}
	if hidden != nil {
		v := *hidden
		m.Hidden = &v
	}
	m.UpdatedAt = s.now().UTC()
	s.data.Games[k] = m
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
