package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func ptr(s string) *string { return &s }

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := Open(path, Values{IGDBClientID: "flag-id"})
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	s.OnChange = func(Values) { changes++ }
	s.Checks.SteamGridDB = func(_ context.Context, key string) error {
		if key != "good-key-1234" {
			return errors.New("invalid API key")
		}
		return nil
	}
	if err := s.Apply(context.Background(), Patch{SteamGridDBKey: ptr("bad")}); err == nil {
		t.Error("bad key saved")
	}
	if err := s.Apply(context.Background(), Patch{SteamGridDBKey: ptr(" good-key-1234 ")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(context.Background(), Patch{IGDBClientID: ptr("other")}); !errors.Is(err, ErrFixed) {
		t.Errorf("fixed value changed: %v", err)
	}
	if err := s.Apply(context.Background(), Patch{IGDBClientSecret: ptr("secret")}); err != nil {
		t.Fatal(err)
	}
	st := s.Status()
	if !st.SteamGridDBKey.Set || st.SteamGridDBKey.Hint != "…1234" || st.SteamGridDBKey.Source != "web" ||
		st.IGDBClientID.Source != "flag" || st.IGDBClientID.Hint != "flag-id" {
		t.Errorf("status %+v", st)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 || changes != 2 {
		t.Errorf("mode %v, changes %d", fi.Mode().Perm(), changes)
	}
	s2, _ := Open(path, Values{})
	if v := s2.Get(); v.SteamGridDBKey != "good-key-1234" || v.IGDBClientID != "" || v.IGDBClientSecret != "secret" {
		t.Errorf("reloaded %+v", v)
	}
	// Both IGDB values are needed.
	if err := s2.Apply(context.Background(), Patch{IGDBClientSecret: ptr("x")}); err == nil {
		t.Error("IGDB secret without id accepted")
	}
	if err := s2.Apply(context.Background(), Patch{SteamGridDBKey: ptr("")}); err != nil || s2.Get().SteamGridDBKey != "" {
		t.Errorf("clear: %v", err)
	}
}
