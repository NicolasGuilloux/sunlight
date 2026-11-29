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
