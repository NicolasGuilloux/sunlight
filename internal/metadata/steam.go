package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// DefaultSteamStoreBase is the Steam store API.
const DefaultSteamStoreBase = "https://store.steampowered.com/api"

// SteamStore finds games on the Steam store, without a key: by Steam app id
// when the game has one, otherwise by exact name (many emulated games exist
// on Steam too). Descriptions are in the asked language.
type SteamStore struct {
	// Details returns the store details of an app (the Steam provider's,
	// which caches them).
	Details func(ctx context.Context, appid uint32, lang string) (provider.Details, error)
	BaseURL string
	Client  *http.Client
}

func (s *SteamStore) Name() string  { return "steam" }
func (s *SteamStore) Enabled() bool { return s.Details != nil }

func (s *SteamStore) Key(g provider.Game, lang string) string {
	if g.SteamAppID != 0 {
		return "app/" + strconv.FormatUint(uint64(g.SteamAppID), 10) + "/" + lang
	}
	if k := nameKey(g.Name, ""); k != "" {
		return "name/" + k + "/" + lang
	}
	return ""
}

func (s *SteamStore) Lookup(ctx context.Context, g provider.Game, lang string) (provider.Enrichment, error) {
	appid := g.SteamAppID
	if appid == 0 {
		id, err := s.search(ctx, g.Name)
		if err != nil {
			return provider.Enrichment{}, err
		}
		appid = id
	}
	d, err := s.Details(ctx, appid, lang)
	if errors.Is(err, provider.ErrNotFound) {
		return provider.Enrichment{}, ErrNoMatch
	}
	if err != nil {
		return provider.Enrichment{}, err
	}
	// Steam's platforms and features (achievements, cloud saves...) are
	// about the Steam version, not an emulated one.
	if g.Platform != "" && g.Platform != "pc" && g.Platform != "windows" && g.Platform != "linux" {
		d.Platforms = nil
	}
	d.Features = nil
	d.URL = "https://store.steampowered.com/app/" + strconv.FormatUint(uint64(appid), 10)
	base := fmt.Sprintf("https://cdn.cloudflare.steamstatic.com/steam/apps/%d/", appid)
	return provider.Enrichment{
		Details:    d,
		Categories: d.Genres,
		Artwork: provider.Artwork{Portrait: base + "library_600x900.jpg", Hero: base + "library_hero.jpg",
			Logo: base + "logo.png", Header: base + "header.jpg"},
	}, nil
}

// search returns the app whose name is exactly the game's.
func (s *SteamStore) search(ctx context.Context, name string) (uint32, error) {
	base := s.BaseURL
	if base == "" {
		base = DefaultSteamStoreBase
	}
	q := url.Values{"term": {name}, "l": {"english"}, "cc": {"US"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/storesearch/?"+q.Encode(), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("steam store search: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden:
		return 0, fmt.Errorf("steam store search: HTTP %d: %w", resp.StatusCode, ErrRateLimited)
	case resp.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("steam store search: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Items []struct {
			Type string `json:"type"`
			Name string `json:"name"`
			ID   uint32 `json:"id"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, fmt.Errorf("steam store search: %w", err)
	}
	for _, it := range body.Items {
		if it.Type == "app" && SameName(name, it.Name) {
			return it.ID, nil
		}
	}
	return 0, ErrNoMatch
}
