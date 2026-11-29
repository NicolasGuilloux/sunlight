package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/artwork"
	"github.com/NicolasGuilloux/sunlight/internal/overrides"
)

func TestMedia(t *testing.T) {
	e, _ := newWebEnv(t)
	store, err := overrides.Open(filepath.Join(t.TempDir(), "overrides.json"))
	if err != nil {
		t.Fatal(err)
	}
	e.server.Overrides = store
	e.server.Providers.Overrides = store
	e.rebuild(t)
	cookie, csrf := webLogin(t, e)
	ck := "sunlight_session=" + cookie

	code, body := e.do(t, "GET", "/v1/manage/games/steam/570/media", "", "", "Cookie", ck)
	if code != 200 || body["steamgriddb"].(map[string]any)["enabled"] != false || body["candidates"] == nil {
		t.Fatalf("media: %d %v", code, body)
	}
	put := `{"steamgriddb_id":42,"igdb_id":7,"artwork":{"hero":"https://img/hero.png"}}`
	if code, body := e.do(t, "PUT", "/v1/manage/games/steam/570/media", "", put, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != 200 {
		t.Fatalf("put: %d %v", code, body)
	}
	_, g := e.do(t, "GET", "/v1/games/steam/570", "", "", "Cookie", ck)
	if g["steamgriddb_id"] != float64(42) || g["igdb_id"] != float64(7) || g["artwork"].(map[string]any)["hero"] != "https://img/hero.png" {
		t.Errorf("game after put: %v", g)
	}
	if code, _ := e.do(t, "PUT", "/v1/manage/games/steam/570/media", "", `{"artwork":{"logo":"/etc/passwd"}}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusBadRequest {
		t.Errorf("local file accepted: %d", code)
	}
	if code, _ := e.do(t, "PUT", "/v1/manage/games/steam/nope/media", "", `{}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusNotFound {
		t.Errorf("unknown game: %d", code)
	}
	if code, _ := e.do(t, "GET", "/v1/manage/media/search?source=igdb&q=x", "", "", "Cookie", ck); code != http.StatusConflict {
		t.Errorf("search without credentials: %d", code)
	}
	// Back to automatic.
	if code, _ := e.do(t, "PUT", "/v1/manage/games/steam/570/media", "", `{}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != 200 {
		t.Errorf("reset: %d", code)
	}
	if _, g := e.do(t, "GET", "/v1/games/steam/570", "", "", "Cookie", ck); g["steamgriddb_id"] != nil {
		t.Errorf("not reset: %v", g)
	}
}

// TestMediaPortraitClean: the media endpoint lists SteamGridDB covers
// without logo, and the choice reaches the game as artwork.portrait_clean.
func TestMediaPortraitClean(t *testing.T) {
	sgdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, q := r.URL.Path, r.URL.Query()
		item := func(u string) {
			fmt.Fprintf(w, `{"success":true,"data":[{"url":%q,"thumb":%q,"width":600,"height":900,"style":%q}]}`, u, u+"?t", q.Get("styles"))
		}
		switch {
		case strings.HasPrefix(p, "/search/autocomplete/"):
			w.Write([]byte(`{"success":true,"data":[{"id":5000,"name":"Dota 2"}]}`))
		case p == "/games/id/5000":
			w.Write([]byte(`{"success":true,"data":{"id":5000,"name":"Dota 2"}}`))
		case p == "/grids/game/5000" && q.Get("styles") == "no_logo" && q.Get("dimensions") == "600x900":
			item("https://sgdb/clean.png")
		case p == "/grids/game/5000" && q.Get("dimensions") == "600x900":
			item("https://sgdb/cover.png")
		default:
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"success":false}`))
		}
	}))
	t.Cleanup(sgdb.Close)
	e, _ := newWebEnv(t)
	store, err := overrides.Open(filepath.Join(t.TempDir(), "overrides.json"))
	if err != nil {
		t.Fatal(err)
	}
	e.server.Overrides = store
	e.server.Providers.Overrides = store
	e.server.SteamGridDB = &artwork.SteamGridDB{Key: "KEY", BaseURL: sgdb.URL}
	e.rebuild(t)
	cookie, csrf := webLogin(t, e)
	ck := "sunlight_session=" + cookie

	code, body := e.do(t, "GET", "/v1/manage/games/steam/570/media", "", "", "Cookie", ck)
	if code != 200 {
		t.Fatalf("media: %d %v", code, body)
	}
	kinds := map[string]string{}
	for _, c := range body["candidates"].([]any) {
		c := c.(map[string]any)
		kinds[c["kind"].(string)] = c["url"].(string)
		if c["source"] != "steamgriddb" {
			t.Errorf("candidate %v", c)
		}
	}
	if kinds["portrait_clean"] != "https://sgdb/clean.png" || kinds["portrait"] != "https://sgdb/cover.png" {
		t.Errorf("candidates %v", body["candidates"])
	}
	if ks := fmt.Sprint(body["kinds"]); !strings.Contains(ks, "portrait_clean") {
		t.Errorf("kinds %s", ks)
	}
	// Any cover can be chosen as the cover without logo.
	put := `{"artwork":{"portrait_clean":"https://sgdb/cover.png"}}`
	if code, body := e.do(t, "PUT", "/v1/manage/games/steam/570/media", "", put, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != 200 ||
		body["override"].(map[string]any)["artwork"].(map[string]any)["portrait_clean"] != "https://sgdb/cover.png" {
		t.Fatalf("put: %d %v", code, body)
	}
	_, g := e.do(t, "GET", "/v1/games/steam/570", "", "", "Cookie", ck)
	if art := g["artwork"].(map[string]any); art["portrait_clean"] != "https://sgdb/cover.png" {
		t.Errorf("game artwork after put: %v", art)
	}
	if code, _ := e.do(t, "PUT", "/v1/manage/games/steam/570/media", "", `{"artwork":{"portrait_clean":"/etc/passwd"}}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != http.StatusBadRequest {
		t.Errorf("local file accepted: %d", code)
	}
}
