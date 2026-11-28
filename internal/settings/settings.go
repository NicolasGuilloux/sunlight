// Package settings keeps the settings that can be changed from the web UI
// (and MCP) without a restart: the API keys of the artwork and metadata
// services. They are saved in <data-dir>/settings.json (mode 0600). A value
// given by flag or environment variable wins and cannot be changed there.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Values are the editable settings.
type Values struct {
	SteamGridDBKey   string `json:"steamgriddb_api_key,omitempty"`
	IGDBClientID     string `json:"igdb_client_id,omitempty"`
	IGDBClientSecret string `json:"igdb_client_secret,omitempty"`
}

// Patch changes some values: a nil field is kept, "" clears it.
type Patch struct {
	SteamGridDBKey   *string `json:"steamgriddb_api_key,omitempty"`
	IGDBClientID     *string `json:"igdb_client_id,omitempty"`
	IGDBClientSecret *string `json:"igdb_client_secret,omitempty"`
}

// ErrFixed: the value comes from a flag or an environment variable.
var ErrFixed = errors.New("set by a flag or environment variable on the server; change it there")

// Checks validate new credentials before they are saved; nil skips.
type Checks struct {
	SteamGridDB func(ctx context.Context, key string) error
	IGDB        func(ctx context.Context, id, secret string) error
}

// Store holds the saved values and the fixed ones.
type Store struct {
	path  string
	fixed Values
	// Checks run on Apply for the services whose values change.
	Checks Checks
	// OnChange runs after a successful Apply.
	OnChange func(Values)

	mu    sync.RWMutex
	saved Values
}

// Open reads path (missing is fine). fixed are the values from flags and
// environment variables.
func Open(path string, fixed Values) (*Store, error) {
	s := &Store{path: path, fixed: fixed}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &s.saved); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return s, nil
}

// Get returns the effective values.
func (s *Store) Get() Values {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v := s.saved
	pick := func(dst *string, fixed string) {
		if fixed != "" {
			*dst = fixed
		}
	}
	pick(&v.SteamGridDBKey, s.fixed.SteamGridDBKey)
	pick(&v.IGDBClientID, s.fixed.IGDBClientID)
	pick(&v.IGDBClientSecret, s.fixed.IGDBClientSecret)
	return v
}

// Apply validates and saves a patch.
func (s *Store) Apply(ctx context.Context, p Patch) error {
	cur := s.Get()
	next := cur
	set := func(name string, dst *string, val *string, fixed string) error {
		if val == nil {
			return nil
		}
		v := strings.TrimSpace(*val)
		if fixed != "" {
			if v == fixed {
				return nil
			}
			return fmt.Errorf("%s: %w", name, ErrFixed)
		}
		*dst = v
		return nil
	}
	if err := errors.Join(
		set("steamgriddb_api_key", &next.SteamGridDBKey, p.SteamGridDBKey, s.fixed.SteamGridDBKey),
		set("igdb_client_id", &next.IGDBClientID, p.IGDBClientID, s.fixed.IGDBClientID),
		set("igdb_client_secret", &next.IGDBClientSecret, p.IGDBClientSecret, s.fixed.IGDBClientSecret),
	); err != nil {
		return err
	}
	if next.SteamGridDBKey != cur.SteamGridDBKey && next.SteamGridDBKey != "" && s.Checks.SteamGridDB != nil {
		if err := s.Checks.SteamGridDB(ctx, next.SteamGridDBKey); err != nil {
			return fmt.Errorf("SteamGridDB key: %w", err)
		}
	}
	igdbChanged := next.IGDBClientID != cur.IGDBClientID || next.IGDBClientSecret != cur.IGDBClientSecret
	if igdbChanged && (next.IGDBClientID == "") != (next.IGDBClientSecret == "") {
		return errors.New("IGDB needs both the Twitch client id and the client secret")
	}
	if igdbChanged && next.IGDBClientID != "" && s.Checks.IGDB != nil {
		if err := s.Checks.IGDB(ctx, next.IGDBClientID, next.IGDBClientSecret); err != nil {
			return fmt.Errorf("IGDB: %w", err)
		}
	}
	s.mu.Lock()
	saved := s.saved
	saved.SteamGridDBKey = unlessFixed(next.SteamGridDBKey, s.fixed.SteamGridDBKey, saved.SteamGridDBKey)
	saved.IGDBClientID = unlessFixed(next.IGDBClientID, s.fixed.IGDBClientID, saved.IGDBClientID)
	saved.IGDBClientSecret = unlessFixed(next.IGDBClientSecret, s.fixed.IGDBClientSecret, saved.IGDBClientSecret)
	err := writeJSON(s.path, saved)
	if err == nil {
		s.saved = saved
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if s.OnChange != nil {
		s.OnChange(s.Get())
	}
	return nil
}

func unlessFixed(next, fixed, saved string) string {
	if fixed != "" {
		return saved
	}
	return next
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Field describes one value without revealing a secret.
type Field struct {
	Set    bool   `json:"set"`
	Source string `json:"source,omitempty"` // "flag" (flag or environment) or "web"
	Hint   string `json:"hint,omitempty"`   // last characters of a secret, or the value itself when public
}

// Status describes the services.
type Status struct {
	SteamGridDBKey   Field `json:"steamgriddb_api_key"`
	IGDBClientID     Field `json:"igdb_client_id"`
	IGDBClientSecret Field `json:"igdb_client_secret"`
}

// Status returns the state of every value.
func (s *Store) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	field := func(fixed, saved string, public bool) Field {
		v, src := saved, "web"
		if fixed != "" {
			v, src = fixed, "flag"
		}
		if v == "" {
			return Field{}
		}
		f := Field{Set: true, Source: src, Hint: v}
		if !public {
			f.Hint = "…" + v[max(0, len(v)-4):]
		}
		return f
	}
	return Status{
		SteamGridDBKey:   field(s.fixed.SteamGridDBKey, s.saved.SteamGridDBKey, false),
		IGDBClientID:     field(s.fixed.IGDBClientID, s.saved.IGDBClientID, true),
		IGDBClientSecret: field(s.fixed.IGDBClientSecret, s.saved.IGDBClientSecret, false),
	}
}
