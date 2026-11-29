// Package artwork finds game artwork for any provider. SteamGridDB is the
// source: by Steam app id when the game has one, otherwise by name.
package artwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// DefaultBaseURL is the SteamGridDB API.
const DefaultBaseURL = "https://www.steamgriddb.com/api/v2"

// ErrNoMatch means SteamGridDB does not know the game.
var ErrNoMatch = errors.New("steamgriddb: no matching game")

// SteamGridDB is a minimal client of the SteamGridDB API v2. An API key is
// free with a SteamGridDB account (Preferences > API).
type SteamGridDB struct {
	Key string
	// KeyFunc, when set, gives the key on every request instead of Key (it
	// can be changed from the web UI).
	KeyFunc func() string
	BaseURL string
	Client  *http.Client
}

// assetKind is a SteamGridDB asset family and the artwork field it fills.
type assetKind struct {
	path   string
	params url.Values
	kind   string // provider.ArtworkKinds
}

var assetKinds = []assetKind{
	{"grids", url.Values{"dimensions": {"600x900"}}, "portrait"},
	{"grids", url.Values{"dimensions": {"600x900"}, "styles": {"no_logo"}}, "portrait_clean"},
	{"grids", url.Values{"dimensions": {"460x215,920x430"}}, "header"},
	{"heroes", nil, "hero"},
	{"logos", nil, "logo"},
	{"icons", nil, "icon"},
}

// Lookup identifies a game on SteamGridDB: by its SteamGridDB id, else its
// Steam app id, else its name.
type Lookup struct {
	GameID     int
	SteamAppID uint32
	Name       string
}

// scope returns the API path of the game's assets.
func (c *SteamGridDB) scope(ctx context.Context, l Lookup) (string, error) {
	switch {
	case l.GameID != 0:
		return "game/" + strconv.Itoa(l.GameID), nil
	case l.SteamAppID != 0:
		return "steam/" + strconv.FormatUint(uint64(l.SteamAppID), 10), nil
	case strings.TrimSpace(l.Name) != "":
		id, err := c.Search(ctx, l.Name)
		if err != nil {
			return "", err
		}
		return "game/" + strconv.Itoa(id), nil
	}
	return "", ErrNoMatch
}

// Artwork fetches the best-rated static image of each kind.
func (c *SteamGridDB) Artwork(ctx context.Context, l Lookup) (provider.Artwork, error) {
	scope, err := c.scope(ctx, l)
	if err != nil {
		return provider.Artwork{}, err
	}
	var out provider.Artwork
	for _, k := range assetKinds {
		res, err := c.assets(ctx, k, scope)
		if err == nil && (len(res) == 0 || res[0].URL == "") {
			err = ErrNoMatch
		}
		if errors.Is(err, ErrNoMatch) {
			if l.GameID == 0 && l.SteamAppID != 0 && k.path == "grids" && out.Empty() {
				return provider.Artwork{}, err // unknown app id, no need to ask the rest
			}
			continue
		}
		if err != nil {
			return provider.Artwork{}, err
		}
		out.Set(k.kind, res[0].URL)
	}
	return out, nil
}

// Game is a game known to SteamGridDB.
type Game struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Year     int    `json:"year,omitempty"`
	Verified bool   `json:"verified,omitempty"`
}

type apiGame struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	ReleaseDate int64  `json:"release_date"`
	Verified    bool   `json:"verified"`
}

func (g apiGame) game() Game {
	out := Game{ID: g.ID, Name: g.Name, Verified: g.Verified}
	if g.ReleaseDate > 0 {
		out.Year = time.Unix(g.ReleaseDate, 0).UTC().Year()
	}
	return out
}

// SearchGames lists the games whose name matches q, best first.
func (c *SteamGridDB) SearchGames(ctx context.Context, q string) ([]Game, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, ErrNoMatch
	}
	var res []apiGame
	if err := c.get(ctx, "/search/autocomplete/"+url.PathEscape(q), nil, &res); err != nil {
		return nil, err
	}
	out := make([]Game, len(res))
	for i, r := range res {
		out[i] = r.game()
	}
	return out, nil
}

// Search returns the SteamGridDB id of the best match for name.
func (c *SteamGridDB) Search(ctx context.Context, name string) (int, error) {
	res, err := c.SearchGames(ctx, name)
	if err != nil {
		return 0, err
	}
	if len(res) == 0 {
		return 0, ErrNoMatch
	}
	// Prefer an exact (case-insensitive) title over the first fuzzy result.
	for _, r := range res {
		if strings.EqualFold(r.Name, strings.TrimSpace(name)) {
			return r.ID, nil
		}
	}
	return res[0].ID, nil
}

// Find returns the SteamGridDB game a lookup designates.
func (c *SteamGridDB) Find(ctx context.Context, l Lookup) (Game, error) {
	scope, err := c.scope(ctx, l)
	if err != nil {
		return Game{}, err
	}
	path := "/games/id/" + strings.TrimPrefix(scope, "game/")
	if strings.HasPrefix(scope, "steam/") {
		path = "/games/" + scope
	}
	var g apiGame
	if err := c.get(ctx, path, nil, &g); err != nil {
		return Game{}, err
	}
	if g.ID == 0 {
		return Game{}, ErrNoMatch
	}
	return g.game(), nil
}

// asset is an image of the SteamGridDB API.
type asset struct {
	URL    string `json:"url"`
	Thumb  string `json:"thumb"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Style  string `json:"style"`
}

// Candidates lists the static images of every kind for a game (the game
// found is returned too), best rated first, at most limit per kind.
func (c *SteamGridDB) Candidates(ctx context.Context, l Lookup, limit int) (Game, []provider.ArtworkCandidate, error) {
	g, err := c.Find(ctx, l)
	if err != nil {
		return Game{}, nil, err
	}
	scope := "game/" + strconv.Itoa(g.ID)
	var out []provider.ArtworkCandidate
	for _, k := range assetKinds {
		res, err := c.assets(ctx, k, scope)
		if errors.Is(err, ErrNoMatch) {
			continue
		}
		if err != nil {
			return g, out, err
		}
		for i, a := range res {
			if i == limit {
				break
			}
			if a.URL == "" {
				continue
			}
			out = append(out, provider.ArtworkCandidate{Kind: k.kind, URL: a.URL, Thumb: a.Thumb,
				Width: a.Width, Height: a.Height, Source: "steamgriddb", Style: a.Style})
		}
	}
	return g, out, nil
}

func (c *SteamGridDB) assets(ctx context.Context, k assetKind, scope string) ([]asset, error) {
	q := url.Values{"types": {"static"}, "nsfw": {"false"}, "humor": {"false"}}
	for key, v := range k.params {
		q[key] = v
	}
	var res []asset
	if err := c.get(ctx, "/"+k.path+"/"+scope, q, &res); err != nil {
		return nil, err
	}
	return res, nil
}

// APIKey returns the key in use.
func (c *SteamGridDB) APIKey() string {
	if c.KeyFunc != nil {
		return c.KeyFunc()
	}
	return c.Key
}

// Check validates a key with a search request.
func (c *SteamGridDB) Check(ctx context.Context, key string) error {
	probe := &SteamGridDB{Key: key, BaseURL: c.BaseURL, Client: c.Client}
	_, err := probe.Search(ctx, "Portal")
	if errors.Is(err, ErrNoMatch) {
		return nil
	}
	return err
}

func (c *SteamGridDB) get(ctx context.Context, path string, q url.Values, data any) error {
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	u := strings.TrimRight(base, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey())
	req.Header.Set("Accept", "application/json")
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("steamgriddb: %w", err)
	}
	defer resp.Body.Close()
	var body struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Errors  []string        `json:"errors"`
	}
	decErr := json.NewDecoder(resp.Body).Decode(&body)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNoMatch
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("steamgriddb: invalid API key (HTTP %d)", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return &HTTPError{Status: resp.StatusCode, Errors: body.Errors}
	case decErr != nil:
		return fmt.Errorf("steamgriddb: %w", decErr)
	case !body.Success:
		return fmt.Errorf("steamgriddb: %s", strings.Join(body.Errors, "; "))
	}
	return json.Unmarshal(body.Data, data)
}

// HTTPError is an unexpected SteamGridDB status (429, 5xx...).
type HTTPError struct {
	Status int
	Errors []string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("steamgriddb: HTTP %d %s", e.Status, strings.Join(e.Errors, "; "))
}
