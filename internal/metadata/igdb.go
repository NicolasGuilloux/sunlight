package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// IGDB endpoints.
const (
	DefaultIGDBBase  = "https://api.igdb.com/v4"
	DefaultTwitchURL = "https://id.twitch.tv/oauth2/token"
	igdbImages       = "https://images.igdb.com/igdb/image/upload/"
)

// IGDB looks games up on igdb.com, which knows every platform (Switch,
// retro consoles...). It needs a Twitch application (free: dev.twitch.tv,
// "Register your application", client credentials). Texts are in English;
// genres and game modes are translated for the labels.
type IGDB struct {
	// Credentials returns the Twitch client id and secret; empty disables
	// the source. Read on every request, so they can change at run time.
	Credentials func() (id, secret string)
	BaseURL     string
	TokenURL    string
	Client      *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
	tokenOf string // client id the token belongs to
}

func (s *IGDB) Name() string { return "igdb" }

func (s *IGDB) Enabled() bool {
	if s.Credentials == nil {
		return false
	}
	id, secret := s.Credentials()
	return id != "" && secret != ""
}

func (s *IGDB) Key(g provider.Game, lang string) string {
	if g.IGDBID != 0 {
		return "id/" + strconv.FormatUint(g.IGDBID, 10) + "/" + lang
	}
	if k := nameKey(g.Name, g.Platform); k != "" {
		return "name/" + k + "/" + lang
	}
	return ""
}

const igdbFields = "fields name,slug,url,summary,storyline,first_release_date,total_rating," +
	"genres.name,themes.name,game_modes.name,platforms.slug,platforms.abbreviation,alternative_names.name," +
	"involved_companies.company.name,involved_companies.developer,involved_companies.publisher," +
	"cover.image_id,artworks.image_id,screenshots.image_id,videos.video_id,videos.name;"

type igdbGame struct {
	ID               uint64  `json:"id"`
	Name             string  `json:"name"`
	URL              string  `json:"url"`
	Summary          string  `json:"summary"`
	Storyline        string  `json:"storyline"`
	FirstReleaseDate int64   `json:"first_release_date"`
	TotalRating      float64 `json:"total_rating"`
	Genres           []named `json:"genres"`
	Themes           []named `json:"themes"`
	GameModes        []named `json:"game_modes"`
	Platforms        []struct {
		Slug         string `json:"slug"`
		Abbreviation string `json:"abbreviation"`
	} `json:"platforms"`
	AlternativeNames  []named `json:"alternative_names"`
	InvolvedCompanies []struct {
		Company   named `json:"company"`
		Developer bool  `json:"developer"`
		Publisher bool  `json:"publisher"`
	} `json:"involved_companies"`
	Cover       *image  `json:"cover"`
	Artworks    []image `json:"artworks"`
	Screenshots []image `json:"screenshots"`
	Videos      []struct {
		VideoID string `json:"video_id"`
		Name    string `json:"name"`
	} `json:"videos"`
}

type named struct {
	Name string `json:"name"`
}

type image struct {
	ImageID string `json:"image_id"`
}

func (s *IGDB) Lookup(ctx context.Context, g provider.Game, lang string) (provider.Enrichment, error) {
	best, err := s.find(ctx, g)
	if err != nil {
		return provider.Enrichment{}, err
	}
	return best.enrichment(lang), nil
}

func quote(q string) string {
	return `"` + strings.NewReplacer(`\`, ``, `"`, ``).Replace(strings.TrimSpace(q)) + `"`
}

// find returns the IGDB game of g: its pinned id, else the best name match.
func (s *IGDB) find(ctx context.Context, g provider.Game) (*igdbGame, error) {
	var query string
	if g.IGDBID != 0 {
		query = igdbFields + " where id = " + strconv.FormatUint(g.IGDBID, 10) + ";"
	} else {
		query = igdbFields + " search " + quote(g.Name) + "; limit 15;"
	}
	var games []igdbGame
	if err := s.post(ctx, "/games", query, &games); err != nil {
		return nil, err
	}
	best := pick(games, g)
	if best == nil {
		return nil, ErrNoMatch
	}
	return best, nil
}

// Game is a game known to IGDB, for choosing the right one.
type Game struct {
	ID        uint64   `json:"id"`
	Name      string   `json:"name"`
	Year      int      `json:"year,omitempty"`
	Platforms []string `json:"platforms,omitempty"`
	Cover     string   `json:"cover,omitempty"`
	URL       string   `json:"url,omitempty"`
}

func (c *igdbGame) summary() Game {
	out := Game{ID: c.ID, Name: c.Name, URL: c.URL}
	if c.FirstReleaseDate > 0 {
		out.Year = time.Unix(c.FirstReleaseDate, 0).UTC().Year()
	}
	for _, p := range c.Platforms {
		if p.Abbreviation != "" {
			out.Platforms = append(out.Platforms, p.Abbreviation)
		}
	}
	if c.Cover != nil && c.Cover.ImageID != "" {
		out.Cover = igdbImages + "t_cover_small_2x/" + c.Cover.ImageID + ".jpg"
	}
	return out
}

// SearchGames lists the games whose name matches q.
func (s *IGDB) SearchGames(ctx context.Context, q string) ([]Game, error) {
	if strings.TrimSpace(q) == "" {
		return nil, ErrNoMatch
	}
	var games []igdbGame
	query := "fields name,url,first_release_date,platforms.abbreviation,cover.image_id; search " + quote(q) + "; limit 20;"
	if err := s.post(ctx, "/games", query, &games); err != nil {
		return nil, err
	}
	out := make([]Game, len(games))
	for i := range games {
		out[i] = games[i].summary()
	}
	return out, nil
}

// Candidates returns the IGDB game of g and its images: the cover as a
// portrait, artworks and screenshots as backgrounds and banners.
func (s *IGDB) Candidates(ctx context.Context, g provider.Game) (Game, []provider.ArtworkCandidate, error) {
	c, err := s.find(ctx, g)
	if err != nil {
		return Game{}, nil, err
	}
	var out []provider.ArtworkCandidate
	img := func(kind, style, id, size, thumb string) {
		out = append(out, provider.ArtworkCandidate{Kind: kind, Source: "igdb", Style: style,
			URL: igdbImages + size + "/" + id + ".jpg", Thumb: igdbImages + thumb + "/" + id + ".jpg"})
	}
	if c.Cover != nil && c.Cover.ImageID != "" {
		img("portrait", "cover", c.Cover.ImageID, "t_cover_big_2x", "t_cover_big")
	}
	for _, kind := range []string{"hero", "header"} {
		for _, a := range c.Artworks {
			img(kind, "artwork", a.ImageID, "t_1080p", "t_screenshot_med")
		}
		for _, a := range c.Screenshots {
			img(kind, "screenshot", a.ImageID, "t_1080p", "t_screenshot_med")
		}
	}
	return c.summary(), out, nil
}

// pick returns the result that matches the game's name (or its pinned id),
// preferring one released on the game's platform.
func pick(games []igdbGame, g provider.Game) *igdbGame {
	var best *igdbGame
	bestScore := 0
	for i := range games {
		c := &games[i]
		score := 0
		switch {
		case g.IGDBID != 0 && c.ID == g.IGDBID:
			return c
		case SameName(g.Name, c.Name):
			score = 3
		case Matches(g.Name, c.Name):
			score = 2
		default:
			for _, a := range c.AlternativeNames {
				if SameName(g.Name, a.Name) {
					score = 2
					break
				}
			}
		}
		if score == 0 {
			continue
		}
		if onPlatform(c, g.Platform) {
			score += 2
		}
		if score > bestScore {
			best, bestScore = c, score
		}
	}
	return best
}

// platformSlugs maps Sunlight platform names to IGDB platform slugs.
var platformSlugs = map[string][]string{
	"switch": {"switch"}, "switch2": {"switch-2", "switch2", "nintendo-switch-2"},
	"ps1": {"ps"}, "psx": {"ps"}, "ps2": {"ps2"}, "ps3": {"ps3"}, "psp": {"psp"}, "vita": {"psvita"},
	"snes": {"snes", "sfam"}, "nes": {"nes", "famicom"}, "n64": {"n64"}, "gc": {"ngc"}, "gamecube": {"ngc"},
	"wii": {"wii"}, "wiiu": {"wiiu"}, "gb": {"gb"}, "gbc": {"gbc"}, "gba": {"gba"}, "nds": {"nds"}, "3ds": {"3ds"},
	"genesis": {"genesis-slash-megadrive"}, "megadrive": {"genesis-slash-megadrive"}, "dreamcast": {"dc"},
	"saturn": {"saturn"}, "xbox": {"xbox"}, "pc": {"win", "linux", "mac"},
}

func onPlatform(c *igdbGame, platform string) bool {
	if platform == "" {
		return false
	}
	want := platformSlugs[strings.ToLower(platform)]
	if want == nil {
		want = []string{strings.ToLower(platform)}
	}
	for _, p := range c.Platforms {
		for _, w := range want {
			if p.Slug == w || strings.EqualFold(p.Abbreviation, w) {
				return true
			}
		}
	}
	return false
}

func (c *igdbGame) enrichment(lang string) provider.Enrichment {
	d := provider.Details{
		Description: c.Summary,
		Source:      "igdb",
		Language:    "en",
		URL:         c.URL,
		FetchedAt:   time.Now().UTC(),
	}
	if c.Storyline != "" {
		d.Description = strings.TrimSpace(d.Description + "\n\n" + c.Storyline)
	}
	d.ShortDescription = firstSentence(c.Summary)
	if c.FirstReleaseDate > 0 {
		t := time.Unix(c.FirstReleaseDate, 0).UTC()
		d.ReleaseDate = t.Format("2006-01-02")
		d.ReleaseDateISO, d.ReleaseYear = d.ReleaseDate, t.Year()
	}
	if c.TotalRating > 0 {
		d.Rating = int(math.Round(c.TotalRating))
	}
	for _, ic := range c.InvolvedCompanies {
		if ic.Developer {
			d.Developers = append(d.Developers, ic.Company.Name)
		}
		if ic.Publisher {
			d.Publishers = append(d.Publishers, ic.Company.Name)
		}
	}
	var cats, tags []string
	for _, t := range c.Themes {
		if t.Name == "Action" {
			cats = append(cats, translate(t.Name, lang))
		}
	}
	for _, x := range c.Genres {
		cats = append(cats, translate(x.Name, lang))
	}
	for _, m := range c.GameModes {
		tags = append(tags, translate(m.Name, lang))
	}
	d.Genres = provider.Labels(cats)
	d.Features = provider.Labels(tags)
	for _, sc := range c.Screenshots {
		d.Screenshots = append(d.Screenshots, provider.Media{
			Thumbnail: igdbImages + "t_screenshot_med/" + sc.ImageID + ".jpg",
			Full:      igdbImages + "t_1080p/" + sc.ImageID + ".jpg",
		})
	}
	for _, v := range c.Videos {
		if v.VideoID != "" {
			d.Movies = append(d.Movies, provider.Movie{Name: v.Name, YouTube: v.VideoID,
				Thumbnail: "https://img.youtube.com/vi/" + v.VideoID + "/hqdefault.jpg"})
		}
	}
	var art provider.Artwork
	if c.Cover != nil && c.Cover.ImageID != "" {
		art.Portrait = igdbImages + "t_cover_big_2x/" + c.Cover.ImageID + ".jpg"
	}
	if len(c.Artworks) > 0 {
		art.Hero = igdbImages + "t_1080p/" + c.Artworks[0].ImageID + ".jpg"
	} else if len(c.Screenshots) > 0 {
		art.Hero = igdbImages + "t_1080p/" + c.Screenshots[0].ImageID + ".jpg"
	}
	return provider.Enrichment{Details: d, Categories: d.Genres, Tags: d.Features, Artwork: art}
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ". "); i > 0 && i < 300 {
		return s[:i+1]
	}
	if len(s) > 300 {
		return ""
	}
	return s
}

// Check validates the credentials by getting a token.
func (s *IGDB) Check(ctx context.Context, id, secret string) error {
	_, _, err := s.newToken(ctx, id, secret)
	return err
}

func (s *IGDB) post(ctx context.Context, path, query string, out any) error {
	for attempt := 0; ; attempt++ {
		tok, id, err := s.bearer(ctx)
		if err != nil {
			return err
		}
		base := s.BaseURL
		if base == "" {
			base = DefaultIGDBBase
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, strings.NewReader(query))
		if err != nil {
			return err
		}
		req.Header.Set("Client-ID", id)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/json")
		resp, err := s.client().Do(req)
		if err != nil {
			return fmt.Errorf("igdb: %w", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusUnauthorized && attempt == 0:
			s.mu.Lock()
			s.token = "" // expired or revoked: get a new one
			s.mu.Unlock()
			continue
		case resp.StatusCode == http.StatusTooManyRequests:
			return fmt.Errorf("igdb: HTTP 429: %w", ErrRateLimited)
		case resp.StatusCode != http.StatusOK:
			return fmt.Errorf("igdb: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("igdb: %w", err)
		}
		return nil
	}
}

func (s *IGDB) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// bearer returns a valid app access token for the current credentials.
func (s *IGDB) bearer(ctx context.Context) (token, id string, err error) {
	id, secret := s.Credentials()
	if id == "" || secret == "" {
		return "", "", errors.New("igdb: no Twitch client id and secret configured")
	}
	s.mu.Lock()
	if s.token != "" && s.tokenOf == id && time.Now().Before(s.expires) {
		t := s.token
		s.mu.Unlock()
		return t, id, nil
	}
	s.mu.Unlock()
	tok, ttl, err := s.newToken(ctx, id, secret)
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	s.token, s.tokenOf, s.expires = tok, id, time.Now().Add(ttl-time.Hour)
	s.mu.Unlock()
	return tok, id, nil
}

func (s *IGDB) newToken(ctx context.Context, id, secret string) (string, time.Duration, error) {
	u := s.TokenURL
	if u == "" {
		u = DefaultTwitchURL
	}
	form := url.Values{"client_id": {id}, "client_secret": {secret}, "grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client().Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("twitch: %w", err)
	}
	defer resp.Body.Close()
	var body struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		Message     string `json:"message"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	if resp.StatusCode != http.StatusOK || body.AccessToken == "" {
		msg := body.Message
		if msg == "" {
			msg = "HTTP " + strconv.Itoa(resp.StatusCode)
		}
		return "", 0, fmt.Errorf("twitch rejected the IGDB credentials: %s", msg)
	}
	ttl := time.Duration(body.ExpiresIn) * time.Second
	if ttl < 2*time.Hour {
		ttl = 2 * time.Hour
	}
	return body.AccessToken, ttl, nil
}
