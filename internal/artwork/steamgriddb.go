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
	set    func(*provider.Artwork, string)
}

var assetKinds = []assetKind{
	{"grids", url.Values{"dimensions": {"600x900"}}, func(a *provider.Artwork, u string) { a.Portrait = u }},
	{"grids", url.Values{"dimensions": {"460x215,920x430"}}, func(a *provider.Artwork, u string) { a.Header = u }},
	{"heroes", nil, func(a *provider.Artwork, u string) { a.Hero = u }},
	{"logos", nil, func(a *provider.Artwork, u string) { a.Logo = u }},
	{"icons", nil, func(a *provider.Artwork, u string) { a.Icon = u }},
}

// Lookup identifies a game on SteamGridDB.
type Lookup struct {
	SteamAppID uint32
	Name       string
}

// Artwork fetches the best-rated static image of each kind. A Steam app id is
// used directly; a name goes through the search first.
func (c *SteamGridDB) Artwork(ctx context.Context, l Lookup) (provider.Artwork, error) {
	var scope string
	switch {
	case l.SteamAppID != 0:
		scope = "steam/" + strconv.FormatUint(uint64(l.SteamAppID), 10)
	case strings.TrimSpace(l.Name) != "":
		id, err := c.Search(ctx, l.Name)
		if err != nil {
			return provider.Artwork{}, err
		}
		scope = "game/" + strconv.Itoa(id)
	default:
		return provider.Artwork{}, ErrNoMatch
	}
	var out provider.Artwork
	for _, k := range assetKinds {
		u, err := c.firstAsset(ctx, k, scope)
		if errors.Is(err, ErrNoMatch) {
			if l.SteamAppID != 0 && k.path == "grids" && out.Empty() {
				return provider.Artwork{}, err // unknown app id, no need to ask the rest
			}
			continue
		}
		if err != nil {
			return provider.Artwork{}, err
		}
		k.set(&out, u)
	}
	return out, nil
}

// Search returns the SteamGridDB id of the best match for name.
func (c *SteamGridDB) Search(ctx context.Context, name string) (int, error) {
	var res []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := c.get(ctx, "/search/autocomplete/"+url.PathEscape(strings.TrimSpace(name)), nil, &res); err != nil {
		return 0, err
	}
	if len(res) == 0 {
		return 0, ErrNoMatch
	}
	// Prefer an exact (case-insensitive) title over the first fuzzy result.
	for _, r := range res {
		if strings.EqualFold(r.Name, name) {
			return r.ID, nil
		}
	}
	return res[0].ID, nil
}

func (c *SteamGridDB) firstAsset(ctx context.Context, k assetKind, scope string) (string, error) {
	q := url.Values{"types": {"static"}, "nsfw": {"false"}, "humor": {"false"}}
	for key, v := range k.params {
		q[key] = v
	}
	var res []struct {
		URL string `json:"url"`
	}
	if err := c.get(ctx, "/"+k.path+"/"+scope, q, &res); err != nil {
		return "", err
	}
	if len(res) == 0 || res[0].URL == "" {
		return "", ErrNoMatch
	}
	return res[0].URL, nil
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
