// Package cache is a small JSON file cache for responses of web services
// (Steam store metadata, SteamGridDB artwork), kept in the data directory so
// it survives restarts and spares the services' rate limits.
package cache

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Dir stores one JSON file per key under a directory.
type Dir struct {
	Path string
	Now  func() time.Time // tests
}

type entry struct {
	SavedAt time.Time       `json:"saved_at"`
	Value   json.RawMessage `json:"value"`
}

var unsafeChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// file maps "sgdb/steam/570" to <Path>/sgdb/steam/570.json. Each segment is
// sanitized, so a key can never escape the directory.
func (d *Dir) file(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		p = unsafeChars.ReplaceAllString(p, "_")
		if p == "" || p == "." || p == ".." {
			p = "_"
		}
		parts[i] = p
	}
	return filepath.Join(append([]string{d.Path}, parts...)...) + ".json"
}

func (d *Dir) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// Get decodes the value saved under key into v when it is younger than maxAge
// (maxAge <= 0: any age). It returns the time it was saved.
func (d *Dir) Get(key string, maxAge time.Duration, v any) (time.Time, bool) {
	if d == nil || d.Path == "" {
		return time.Time{}, false
	}
	b, err := os.ReadFile(d.file(key))
	if err != nil {
		return time.Time{}, false
	}
	var e entry
	if json.Unmarshal(b, &e) != nil {
		return time.Time{}, false
	}
	if maxAge > 0 && d.now().Sub(e.SavedAt) > maxAge {
		return e.SavedAt, false
	}
	if json.Unmarshal(e.Value, v) != nil {
		return time.Time{}, false
	}
	return e.SavedAt, true
}

// Put saves v under key (atomically).
func (d *Dir) Put(key string, v any) error {
	if d == nil || d.Path == "" {
		return errors.New("cache disabled")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(entry{SavedAt: d.now().UTC(), Value: raw})
	f := d.file(key)
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), f)
}
