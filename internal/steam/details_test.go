package steam

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/cache"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

const appDetails570 = `{"570":{"success":true,"data":{
	"type":"game","name":"Dota 2","steam_appid":570,"required_age":"0","is_free":true,
	"short_description":"Chaque jour, des millions de joueurs s&#39;affrontent.",
	"about_the_game":"<h1>Le jeu</h1><p>Dota est <strong>profond</strong>.<br>Toujours.</p><ul><li>Un</li><li>Deux</li></ul>",
	"supported_languages":"Anglais<strong>*</strong>, Français",
	"website":"http://www.dota2.com/",
	"developers":["Valve"],"publishers":["Valve"],
	"platforms":{"windows":true,"mac":false,"linux":true},
	"metacritic":{"score":90,"url":"https://www.metacritic.com/game/pc/dota-2"},
	"categories":[{"id":1,"description":"Multijoueur"},{"id":28,"description":"Compatibilité contrôleur complète"}],
	"genres":[{"id":"1","description":"Action"},{"id":"2","description":"Stratégie"}],
	"screenshots":[{"id":0,"path_thumbnail":"https://cdn/ss1_600.jpg","path_full":"https://cdn/ss1.jpg"}],
	"movies":[{"id":1,"name":"Trailer","thumbnail":"https://cdn/m.jpg","mp4":{"480":"https://cdn/480.mp4","max":"https://cdn/max.mp4"}},
	          {"id":2,"name":"New","thumbnail":"https://cdn/n.jpg","hls_h264":"https://cdn/n.m3u8"}],
	"release_date":{"coming_soon":false,"date":"9 juil. 2013"},
	"controller_support":"full"}}}`

func TestDetails(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		if r.URL.Path != "/appdetails" || r.URL.Query().Get("appids") == "" {
			t.Errorf("unexpected request %s", r.URL)
		}
		switch r.URL.Query().Get("appids") {
		case "570":
			if l := r.URL.Query().Get("l"); l != "french" {
				t.Errorf("language %q", l)
			}
			w.Write([]byte(appDetails570))
		default:
			w.Write([]byte(`{"999":{"success":false}}`))
		}
	}))
	defer srv.Close()

	s, _, _ := newTestProvider(t, false)
	s.cfg.StoreAPIBase = srv.URL
	c := &cache.Dir{Path: t.TempDir()}
	s.cfg.Cache = c

	d, err := s.Details(context.Background(), "570", "fr-FR")
	if err != nil {
		t.Fatal(err)
	}
	if d.ShortDescription != "Chaque jour, des millions de joueurs s'affrontent." {
		t.Errorf("short %q", d.ShortDescription)
	}
	if want := "Le jeu\nDota est profond.\nToujours.\n\n• Un\n• Deux"; d.Description != want {
		t.Errorf("description %q, want %q", d.Description, want)
	}
	if !strings.Contains(d.DescriptionHTML, "<strong>") || d.Source != "steam-store" || d.Language != "fr" {
		t.Errorf("details %+v", d)
	}
	if len(d.Genres) != 2 || d.Genres[1] != "Stratégie" || len(d.Features) != 2 || d.Developers[0] != "Valve" {
		t.Errorf("lists %+v", d)
	}
	if strings.Join(d.Platforms, ",") != "windows,linux" || d.Metacritic.Score != 90 || d.ControllerSupport != "full" {
		t.Errorf("platforms/metacritic %+v", d)
	}
	if len(d.Movies) != 2 || d.Movies[0].MP4 != "https://cdn/max.mp4" || d.Movies[1].HLS != "https://cdn/n.m3u8" {
		t.Errorf("movies %+v", d.Movies)
	}
	if d.ReleaseDate != "9 juil. 2013" || d.Screenshots[0].Full != "https://cdn/ss1.jpg" || d.Languages != "Anglais*, Français" {
		t.Errorf("misc %+v", d)
	}

	// Cached: no second request.
	if _, err := s.Details(context.Background(), "570", "fr"); err != nil || calls.Load() != 1 {
		t.Errorf("cache miss: %d calls, %v", calls.Load(), err)
	}
	// Expired cache and a failing store: the stale copy is served.
	s.cfg.DetailsTTL = 1
	fail.Store(true)
	if d, err := s.Details(context.Background(), "570", "fr"); err != nil || d.ShortDescription == "" {
		t.Errorf("stale fallback: %v", err)
	}
	fail.Store(false)
	if _, err := s.Details(context.Background(), "999", "en"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("delisted app: %v", err)
	}
}

func TestSteamLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"fr": "french", "fr-FR": "french", "pt_BR": "brazilian", "pt": "portuguese",
		"zh-TW": "tchinese", "ja": "japanese", "": "english", "xx": "english", "EN-us": "english",
	} {
		if got := SteamLanguage(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestHTMLToTextHeadings(t *testing.T) {
	in := `of Pyre.<h2 class="bb_tag">BATTLE OUT OF HELL</h2>As the immortal Prince<br>of the Underworld.`
	want := "of Pyre.\nBATTLE OUT OF HELL\nAs the immortal Prince\nof the Underworld."
	if got := HTMLToText(in); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
