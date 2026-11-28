package metadata

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func TestMatching(t *testing.T) {
	for _, c := range []struct {
		q, c string
		want bool
	}{
		{"The Legend of Zelda: Tears of the Kingdom", "The Legend of Zelda - Tears of the Kingdom", true},
		{"Pokémon Legends Arceus", "Pokemon Legends: Arceus", true},
		{"Zelda Echoes of Wisdom", "The Legend of Zelda: Echoes of Wisdom", true},
		{"Mario Kart", "Mario Kart 8", false},                     // too short to drop a word
		{"Super Mario Galaxy", "Super Mario Galaxy 2", false},     // a sequel
		{"Final Fantasy Seven", "Final Fantasy Seven VII", false}, // roman numeral
		{"Metroid Dread", "Metroid Prime", false},
		{"Celeste", "Celeste", true},
	} {
		if got := Matches(c.q, c.c); got != c.want {
			t.Errorf("Matches(%q, %q) = %v", c.q, c.c, got)
		}
	}
}

func TestSteamStore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("term") == "Celeste" {
			io.WriteString(w, `{"items":[{"type":"app","name":"Celeste Classic","id":1},{"type":"app","name":"Celeste","id":504230}]}`)
			return
		}
		io.WriteString(w, `{"items":[{"type":"app","name":"Something else","id":2}]}`)
	}))
	defer srv.Close()
	var asked uint32
	s := &SteamStore{BaseURL: srv.URL, Details: func(_ context.Context, appid uint32, lang string) (provider.Details, error) {
		asked = appid
		return provider.Details{Description: "climb", Developers: []string{"Maddy Makes Games"}, Genres: []string{"Indépendant"},
			Features: []string{"Succès Steam"}, Platforms: []string{"windows"}, Source: "steam-store", Language: lang}, nil
	}}
	e, err := s.Lookup(context.Background(), provider.Game{Name: "Celeste", Platform: "switch"}, "fr")
	if err != nil || asked != 504230 {
		t.Fatalf("lookup %v %d", err, asked)
	}
	if e.Categories[0] != "Indépendant" || e.Details.Features != nil || e.Details.Platforms != nil || !strings.Contains(e.Artwork.Portrait, "504230") {
		t.Errorf("enrichment %+v", e)
	}
	if _, err := s.Lookup(context.Background(), provider.Game{Name: "Metroid Dread"}, "fr"); err != ErrNoMatch {
		t.Errorf("fuzzy result accepted: %v", err)
	}
}

func fakeIGDB(t *testing.T, tokens *int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			r.ParseForm()
			if r.Form.Get("client_secret") != "good" {
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, `{"status":403,"message":"invalid client secret"}`)
				return
			}
			atomic.AddInt32(tokens, 1)
			io.WriteString(w, `{"access_token":"tok","expires_in":5000000,"token_type":"bearer"}`)
		case "/games":
			if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("Client-ID") != "cid" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `search "Metroid Dread"`) {
				io.WriteString(w, `[]`)
				return
			}
			io.WriteString(w, `[
			 {"id":1,"name":"Metroid Dread Demo","platforms":[{"slug":"switch"}]},
			 {"id":2,"name":"Metroid Dread","url":"https://www.igdb.com/games/metroid-dread","summary":"Samus is back. Escape planet ZDR.",
			  "first_release_date":1633651200,"total_rating":88.6,
			  "genres":[{"name":"Platform"},{"name":"Adventure"}],"themes":[{"name":"Action"},{"name":"Science fiction"}],
			  "game_modes":[{"name":"Single player"}],"platforms":[{"slug":"switch"}],
			  "involved_companies":[{"company":{"name":"MercurySteam"},"developer":true},{"company":{"name":"Nintendo"},"publisher":true}],
			  "cover":{"image_id":"co1"},"screenshots":[{"image_id":"sc1"}],"videos":[{"video_id":"yt1","name":"Trailer"}]}]`)
		}
	}))
}

func TestIGDB(t *testing.T) {
	var tokens int32
	srv := fakeIGDB(t, &tokens)
	defer srv.Close()
	secret := "good"
	s := &IGDB{BaseURL: srv.URL, TokenURL: srv.URL + "/token", Credentials: func() (string, string) { return "cid", secret }}
	if err := s.Check(context.Background(), "cid", "bad"); err == nil || !strings.Contains(err.Error(), "invalid client secret") {
		t.Errorf("bad secret: %v", err)
	}
	e, err := s.Lookup(context.Background(), provider.Game{Name: "Metroid Dread", Platform: "switch"}, "fr")
	if err != nil {
		t.Fatal(err)
	}
	d := e.Details
	if d.ReleaseDate != "2021-10-08" || d.Rating != 89 || d.Developers[0] != "MercurySteam" || d.Publishers[0] != "Nintendo" ||
		d.ShortDescription != "Samus is back." || d.Movies[0].YouTube != "yt1" || !strings.Contains(e.Artwork.Portrait, "co1") {
		t.Errorf("details %+v", e)
	}
	if strings.Join(e.Categories, ",") != "Action,Plates-formes,Aventure" || e.Tags[0] != "Solo" {
		t.Errorf("labels %v %v", e.Categories, e.Tags)
	}
	if _, err := s.Lookup(context.Background(), provider.Game{Name: "Unknown"}, "fr"); err != ErrNoMatch {
		t.Errorf("unknown: %v", err)
	}
	if tokens != 1 {
		t.Errorf("token fetched %d times", tokens)
	}
	secret = ""
	if s.Enabled() {
		t.Error("enabled without credentials")
	}
}

type fakeSource struct {
	name    string
	calls   int
	results map[string]provider.Enrichment
}

func (f *fakeSource) Name() string                            { return f.name }
func (f *fakeSource) Enabled() bool                           { return true }
func (f *fakeSource) Key(g provider.Game, lang string) string { return g.ID + "/" + lang }
func (f *fakeSource) Lookup(_ context.Context, g provider.Game, _ string) (provider.Enrichment, error) {
	f.calls++
	if e, ok := f.results[g.ID]; ok {
		return e, nil
	}
	return provider.Enrichment{}, ErrNoMatch
}

func TestResolver(t *testing.T) {
	steam := &fakeSource{name: "steam", results: map[string]provider.Enrichment{
		"celeste": {Details: provider.Details{Description: "fr text", Source: "steam-store"}, Categories: []string{"Indépendant"}},
	}}
	igdb := &fakeSource{name: "igdb", results: map[string]provider.Enrichment{
		"celeste": {Details: provider.Details{Description: "en text", Developers: []string{"EXOK"}, Source: "igdb"},
			Categories: []string{"Plates-formes"}, Tags: []string{"Solo"}, Artwork: provider.Artwork{Portrait: "igdb://cover"}},
	}}
	r := &Resolver{Sources: []Source{steam, igdb}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Delay: time.Millisecond}
	g := provider.Game{Provider: "custom", ID: "celeste", Name: "Celeste"}
	if _, ok := r.Cached(g, "fr"); ok {
		t.Fatal("cached before any lookup")
	}
	e, err := r.Resolve(context.Background(), g, "fr")
	if err != nil {
		t.Fatal(err)
	}
	if e.Details.Description != "fr text" || e.Details.Developers[0] != "EXOK" || e.Details.Source != "steam-store+igdb" ||
		e.Categories[0] != "Indépendant" || e.Tags[0] != "Solo" || e.Artwork.Portrait != "igdb://cover" {
		t.Errorf("merged %+v", e)
	}
	if c, ok := r.Cached(g, "fr"); !ok || c.Details.Description != "fr text" {
		t.Errorf("cached %+v %v", c, ok)
	}
	// Misses are remembered too.
	miss := provider.Game{Provider: "custom", ID: "nope", Name: "Nope"}
	r.Resolve(context.Background(), miss, "fr")
	if e, ok := r.Cached(miss, "fr"); !ok || !e.Empty() {
		t.Errorf("miss %+v %v", e, ok)
	}
	if steam.calls != 2 || igdb.calls != 2 {
		t.Errorf("calls %d %d", steam.calls, igdb.calls)
	}
}
