package steam

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Cache stores web service responses (see internal/cache).
type Cache interface {
	Get(key string, maxAge time.Duration, v any) (time.Time, bool)
	Put(key string, v any) error
}

// Details implements provider.MetadataSource with the public Steam store API
// (store.steampowered.com/api/appdetails, no key). Responses are cached for
// Config.DetailsTTL per game and language; on a failed refresh an older cached
// copy is returned. The store allows about 200 requests per 5 minutes.
func (s *Provider) Details(ctx context.Context, id, lang string) (provider.Details, error) {
	appid, err := parseAppID(id)
	if err != nil {
		return provider.Details{}, err
	}
	steamLang := SteamLanguage(lang)
	key := detailsKey(appid, steamLang)
	var d provider.Details
	if s.cfg.Cache != nil {
		if _, ok := s.cfg.Cache.Get(key, s.cfg.DetailsTTL, &d); ok {
			return d, nil
		}
	}
	d, err = s.fetchDetails(ctx, appid, steamLang)
	if err != nil {
		var stale provider.Details
		if s.cfg.Cache != nil {
			if _, ok := s.cfg.Cache.Get(key, 0, &stale); ok {
				s.log.Warn("steam store details failed, using the cached copy", "appid", appid, "err", err)
				return stale, nil
			}
		}
		return provider.Details{}, err
	}
	if s.cfg.Cache != nil {
		if err := s.cfg.Cache.Put(key, d); err != nil {
			s.log.Debug("cache details", "err", err)
		}
	}
	s.rememberFacet(appid, lang, d)
	return d, nil
}

// appDetails is the subset of the appdetails response we use.
type appDetails struct {
	Type                string          `json:"type"`
	Name                string          `json:"name"`
	RequiredAge         json.RawMessage `json:"required_age"` // number or string
	ShortDescription    string          `json:"short_description"`
	DetailedDescription string          `json:"detailed_description"`
	AboutTheGame        string          `json:"about_the_game"`
	SupportedLanguages  string          `json:"supported_languages"`
	Website             string          `json:"website"`
	Developers          []string        `json:"developers"`
	Publishers          []string        `json:"publishers"`
	ControllerSupport   string          `json:"controller_support"`
	Platforms           map[string]bool `json:"platforms"`
	Metacritic          *struct {
		Score int    `json:"score"`
		URL   string `json:"url"`
	} `json:"metacritic"`
	Categories []struct {
		Description string `json:"description"`
	} `json:"categories"`
	Genres []struct {
		Description string `json:"description"`
	} `json:"genres"`
	Screenshots []struct {
		Thumbnail string `json:"path_thumbnail"`
		Full      string `json:"path_full"`
	} `json:"screenshots"`
	Movies []struct {
		Name      string            `json:"name"`
		Thumbnail string            `json:"thumbnail"`
		MP4       map[string]string `json:"mp4"`
		WebM      map[string]string `json:"webm"`
		HLS       string            `json:"hls_h264"`
	} `json:"movies"`
	ReleaseDate struct {
		ComingSoon bool   `json:"coming_soon"`
		Date       string `json:"date"`
	} `json:"release_date"`
}

func (s *Provider) fetchDetails(ctx context.Context, appid uint32, steamLang string) (provider.Details, error) {
	q := url.Values{"appids": {strconv.FormatUint(uint64(appid), 10)}, "l": {steamLang}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.StoreAPIBase+"/appdetails?"+q.Encode(), nil)
	if err != nil {
		return provider.Details{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.cfg.HTTPClient.Do(req)
	if err != nil {
		return provider.Details{}, fmt.Errorf("steam store: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return provider.Details{}, fmt.Errorf("steam store: HTTP %d", resp.StatusCode)
	}
	var body map[string]struct {
		Success bool       `json:"success"`
		Data    appDetails `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return provider.Details{}, fmt.Errorf("steam store: %w", err)
	}
	entry, ok := body[strconv.FormatUint(uint64(appid), 10)]
	if !ok || !entry.Success {
		// Delisted or region-locked apps answer success=false.
		return provider.Details{}, fmt.Errorf("steam store: no details for app %d: %w", appid, provider.ErrNotFound)
	}
	return mapDetails(entry.Data, steamLang), nil
}

func mapDetails(a appDetails, steamLang string) provider.Details {
	descHTML := a.AboutTheGame
	if descHTML == "" {
		descHTML = a.DetailedDescription
	}
	d := provider.Details{
		ShortDescription:  HTMLToText(a.ShortDescription),
		Description:       HTMLToText(descHTML),
		DescriptionHTML:   descHTML,
		Developers:        a.Developers,
		Publishers:        a.Publishers,
		ReleaseDate:       a.ReleaseDate.Date,
		ComingSoon:        a.ReleaseDate.ComingSoon,
		Website:           a.Website,
		RequiredAge:       parseLooseInt(a.RequiredAge),
		ControllerSupport: a.ControllerSupport,
		Languages:         HTMLToText(a.SupportedLanguages),
		Source:            "steam-store",
		Language:          isoLanguage(steamLang),
		FetchedAt:         time.Now().UTC(),
	}
	for _, g := range a.Genres {
		d.Genres = append(d.Genres, g.Description)
	}
	for _, c := range a.Categories {
		d.Features = append(d.Features, c.Description)
	}
	for _, p := range []string{"windows", "linux", "mac"} {
		if a.Platforms[p] {
			d.Platforms = append(d.Platforms, p)
		}
	}
	if a.Metacritic != nil && a.Metacritic.Score > 0 {
		d.Metacritic = &provider.Score{Score: a.Metacritic.Score, URL: a.Metacritic.URL}
	}
	for _, sc := range a.Screenshots {
		d.Screenshots = append(d.Screenshots, provider.Media{Thumbnail: sc.Thumbnail, Full: sc.Full})
	}
	for _, m := range a.Movies {
		d.Movies = append(d.Movies, provider.Movie{
			Name: m.Name, Thumbnail: m.Thumbnail,
			MP4: pickVideo(m.MP4), WebM: pickVideo(m.WebM), HLS: m.HLS,
		})
	}
	return d
}

func pickVideo(m map[string]string) string {
	if v := m["max"]; v != "" {
		return v
	}
	return m["480"]
}

func parseLooseInt(raw json.RawMessage) int {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	n, _ := strconv.Atoi(s)
	return n
}

// steamLanguages maps ISO 639-1 codes to the Steam API language names.
var steamLanguages = map[string]string{
	"en": "english", "fr": "french", "de": "german", "es": "spanish", "it": "italian",
	"pt": "portuguese", "pt-br": "brazilian", "ru": "russian", "pl": "polish", "nl": "dutch",
	"sv": "swedish", "da": "danish", "fi": "finnish", "no": "norwegian", "nb": "norwegian",
	"cs": "czech", "hu": "hungarian", "ro": "romanian", "tr": "turkish", "uk": "ukrainian",
	"el": "greek", "bg": "bulgarian", "ja": "japanese", "ko": "koreana", "th": "thai",
	"vi": "vietnamese", "zh": "schinese", "zh-cn": "schinese", "zh-tw": "tchinese",
	"zh-hk": "tchinese", "ar": "arabic", "es-419": "latam", "id": "indonesian",
}

// SteamLanguage converts "fr", "fr-FR" or "pt_BR" to the Steam name
// ("french", "brazilian"). Unknown codes give "english".
func SteamLanguage(lang string) string {
	l := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(lang), "_", "-"))
	if v, ok := steamLanguages[l]; ok {
		return v
	}
	if base, _, ok := strings.Cut(l, "-"); ok {
		if v, ok := steamLanguages[base]; ok {
			return v
		}
	}
	return "english"
}

func isoLanguage(steamLang string) string {
	for _, k := range []string{"en", "fr", "de", "es", "it", "pt", "ru", "pl", "nl", "ja", "zh"} {
		if steamLanguages[k] == steamLang {
			return k
		}
	}
	for k, v := range steamLanguages {
		if v == steamLang {
			return k
		}
	}
	return "en"
}

var (
	reBreak = regexp.MustCompile(`(?i)<br\s*/?>|<h[1-6][^>]*>|</(p|div|h[1-6]|ul|ol)>`)
	reItem  = regexp.MustCompile(`(?i)<li[^>]*>`)
	reTag   = regexp.MustCompile(`<[^>]*>`)
	reSpace = regexp.MustCompile(`[ \t\r\f\v]+`)
	reLines = regexp.MustCompile(`\n\s*\n\s*\n+`)
)

// HTMLToText turns the store's HTML snippets into readable plain text.
func HTMLToText(s string) string {
	if s == "" {
		return ""
	}
	s = reBreak.ReplaceAllString(s, "\n")
	s = reItem.ReplaceAllString(s, "\n• ")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = reSpace.ReplaceAllString(s, " ")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	s = strings.Join(lines, "\n")
	s = reLines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
