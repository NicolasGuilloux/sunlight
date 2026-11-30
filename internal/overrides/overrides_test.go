package overrides

import (
	"path/filepath"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "overrides.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	o := provider.Override{SteamGridDBID: 42, IGDBID: 7, Artwork: provider.Artwork{Hero: "https://x/h.png"}}
	if err := s.Set("steam", "620", o); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.Override("steam", "620"); got != o {
		t.Errorf("reloaded %+v, want %+v", got, o)
	}
	if err := s2.Set("steam", "620", provider.Override{}); err != nil {
		t.Fatal(err)
	}
	if got := s2.Override("steam", "620"); !got.Empty() {
		t.Errorf("not removed: %+v", got)
	}
}

func TestValidate(t *testing.T) {
	own := provider.Artwork{Portrait: "/srv/art/p.png"}
	ok := []provider.Override{
		{Artwork: provider.Artwork{Hero: "https://cdn/h.png"}},
		{Artwork: provider.Artwork{Hero: "/srv/art/p.png"}}, // the provider's own file, for another kind
		{SteamGridDBID: 1, IGDBID: 2},
		{Artwork: provider.Artwork{PortraitClean: "https://cdn/clean.png"}},
		{Artwork: provider.Artwork{PortraitClean: "/srv/art/p.png"}}, // any cover may be chosen
	}
	for _, o := range ok {
		if err := Validate(o, own); err != nil {
			t.Errorf("%+v: %v", o, err)
		}
	}
	bad := []provider.Override{
		{Artwork: provider.Artwork{Logo: "/etc/shadow"}},
		{Artwork: provider.Artwork{Logo: "http://plain/x.png"}},
		{Artwork: provider.Artwork{PortraitClean: "/etc/passwd"}},
		{SteamGridDBID: -1},
	}
	for _, o := range bad {
		if err := Validate(o, own); err == nil {
			t.Errorf("%+v: accepted", o)
		}
	}
}

func TestReadyKeptApartFromMedia(t *testing.T) {
	path := filepath.Join(t.TempDir(), "overrides.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Ready("steam", "570") != nil {
		t.Fatal("ready without a setting")
	}
	c := &provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "log", Path: "/x", Pattern: "y"}}}
	if err := s.SetReady("steam", "570", c); err != nil {
		t.Fatal(err)
	}
	// Saving the media keeps the ready configuration, and the reverse.
	if err := s.Set("steam", "570", provider.Override{SteamGridDBID: 7}); err != nil {
		t.Fatal(err)
	}
	if got := s.Ready("steam", "570"); got == nil || got.Probes[0].Pattern != "y" {
		t.Fatalf("ready after media save: %+v", got)
	}
	s2, _ := Open(path)
	if s2.Override("steam", "570").SteamGridDBID != 7 || s2.Ready("steam", "570") == nil {
		t.Fatal("not persisted")
	}
	s2.SetReady("steam", "570", nil)
	if s2.Ready("steam", "570") != nil || s2.Override("steam", "570").SteamGridDBID != 7 {
		t.Fatal("reset ready dropped the media")
	}
	s2.Set("steam", "570", provider.Override{})
	if len(s2.data.Games) != 0 {
		t.Errorf("empty entry kept: %+v", s2.data.Games)
	}
	// An empty configuration counts as none.
	s2.SetReady("steam", "1", &provider.ReadyConfig{})
	if s2.Ready("steam", "1") != nil {
		t.Error("empty config stored")
	}
}
