package api

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/activity"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/marks"
)

// withLibraryState gives the test server a play history and marks.
func withLibraryState(t *testing.T, e *testEnv) (*activity.Store, *marks.Store) {
	dir := t.TempDir()
	h, err := activity.Open(filepath.Join(dir, "activity.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := marks.Open(filepath.Join(dir, "marks.json"))
	if err != nil {
		t.Fatal(err)
	}
	e.server.History, e.server.Marks = h, m
	e.server.Providers.History, e.server.Providers.Marks = h, m
	e.rebuild(t)
	return h, m
}

func names(body map[string]any) []string {
	var out []string
	for _, g := range body["games"].([]any) {
		out = append(out, g.(map[string]any)["name"].(string))
	}
	return out
}

func TestPlayHistoryAndSorting(t *testing.T) {
	e := newEnv(t)
	h, _ := withLibraryState(t, e)
	tok := e.pair(t)
	now := time.Now().UTC().Truncate(time.Second)
	h.Record(activity.Entry{Provider: "emu", GameID: "zelda", Name: "Zelda", StartedAt: now.Add(-2 * time.Hour), EndedAt: now.Add(-time.Hour), EndReason: "exited"})
	h.Record(activity.Entry{Provider: "steam", GameID: "570", Name: "Dota 2", StartedAt: now.Add(-30 * time.Minute), EndedAt: now, EndReason: "stopped"})
	e.store.mu.Lock()
	g := e.store.games["620"]
	g.SizeOnDisk = 100
	e.store.games["620"] = g
	e.store.mu.Unlock()

	code, body := e.do(t, "GET", "/v1/games/emu/zelda", tok, "")
	act, _ := body["activity"].(map[string]any)
	if code != 200 || act == nil || act["sessions"] != 1.0 || act["total_seconds"] != 3600.0 || act["last_session_seconds"] != 3600.0 {
		t.Fatalf("game activity: %d %v", code, body)
	}
	if body["last_played"] == nil || body["playtime_minutes"] != 60.0 {
		t.Errorf("last_played / playtime from the history: %v", body)
	}
	for query, want := range map[string][]string{
		"sort=recent":             {"Dota 2", "Zelda", "Portal 2"},
		"sort=recent&limit=2":     {"Dota 2", "Zelda"},
		"sort=playtime":           {"Zelda", "Dota 2", "Portal 2"},
		"sort=size":               {"Portal 2", "Dota 2", "Zelda"},
		"sort=name":               {"Dota 2", "Portal 2", "Zelda"},
		"played=false":            {"Portal 2"},
		"played=true&sort=recent": {"Dota 2", "Zelda"},
		"state=not_installed":     {"Portal 2"},
		"state=installed&state=x": {"Dota 2", "Zelda"},
		"installed=true&limit=1":  {"Dota 2"},
	} {
		code, body := e.do(t, "GET", "/v1/games?"+query, tok, "")
		if got := names(body); code != 200 || len(got) != len(want) || (len(got) > 0 && got[0] != want[0]) || (len(got) > 1 && got[1] != want[1]) {
			t.Errorf("games?%s: %d %v, want %v", query, code, got, want)
		}
	}
	if _, body := e.do(t, "GET", "/v1/games?limit=1", tok, ""); body["total"] != 3.0 {
		t.Errorf("total before limit: %v", body["total"])
	}
	for _, q := range []string{"sort=random", "limit=-1", "limit=x"} {
		if code, body := e.do(t, "GET", "/v1/games?"+q, tok, ""); code != 400 || errCode(body) != "bad_request" {
			t.Errorf("games?%s: %d %v", q, code, body)
		}
	}

	code, body = e.do(t, "GET", "/v1/activity", tok, "")
	sessions := body["sessions"].([]any)
	if code != 200 || len(sessions) != 2 || sessions[0].(map[string]any)["game_id"] != "570" || sessions[0].(map[string]any)["seconds"] != 1800.0 {
		t.Errorf("activity: %d %v", code, body)
	}
	if _, body := e.do(t, "GET", "/v1/activity?provider=emu&limit=5", tok, ""); len(body["sessions"].([]any)) != 1 {
		t.Errorf("activity of one provider: %v", body)
	}
	if _, body := e.do(t, "GET", "/v1/activity?provider=steam&id=620", tok, ""); len(body["sessions"].([]any)) != 0 {
		t.Errorf("activity of a game never played: %v", body)
	}
}

func TestActivityWithoutHistory(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)
	if code, body := e.do(t, "GET", "/v1/activity", tok, ""); code != 200 || len(body["sessions"].([]any)) != 0 {
		t.Errorf("activity without a history: %d %v", code, body)
	}
}

func TestMarks(t *testing.T) {
	e := newEnv(t)
	withLibraryState(t, e)
	tok := e.pair(t)
	evs, stop := e.broker.Subscribe(10)
	defer stop()

	code, body := e.do(t, "POST", "/v1/games/steam/620/favorite", tok, "")
	if code != 200 || body["favorite"] != true || body["hidden"] != false || body["name"] != "Portal 2" {
		t.Fatalf("favorite: %d %v", code, body)
	}
	if ev := <-evs; ev.Type != events.MarksUpdated || ev.Data.(MarksChange).ID != "620" {
		t.Errorf("event %+v", ev)
	}
	if code, body := e.do(t, "POST", "/v1/games/emu/zelda/hidden", tok, ""); code != 200 || body["hidden"] != true {
		t.Fatalf("hide: %d %v", code, body)
	}
	if _, body := e.do(t, "GET", "/v1/games/steam/620", tok, ""); body["favorite"] != true {
		t.Errorf("game after favorite: %v", body)
	}
	for query, want := range map[string]int{
		"favorite=true": 1,
		"hidden=false":  2,
		"hidden=true":   1,
		"":              3, // hidden games stay in the default list
	} {
		if _, body := e.do(t, "GET", "/v1/games?"+query, tok, ""); len(body["games"].([]any)) != want {
			t.Errorf("games?%s: %v", query, names(body))
		}
	}
	if code, body := e.do(t, "DELETE", "/v1/games/steam/620/favorite", tok, ""); code != 200 || body["favorite"] != false {
		t.Errorf("unfavorite: %d %v", code, body)
	}
	if code, body := e.do(t, "DELETE", "/v1/games/emu/zelda/hidden", tok, ""); code != 200 || body["hidden"] != false {
		t.Errorf("unhide: %d %v", code, body)
	}
	for path, want := range map[string]int{
		"/v1/games/steam/999/favorite": http.StatusNotFound,
		"/v1/games/steam/x/favorite":   http.StatusBadRequest,
		"/v1/games/gog/1/hidden":       http.StatusNotFound,
	} {
		if code, _ := e.do(t, "POST", path, tok, ""); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
}

// A provider's own favorite (Steam's Favorites collection) shows until a
// client sets a mark.
func TestMarksOverrideProvider(t *testing.T) {
	e := newEnv(t)
	withLibraryState(t, e)
	tok := e.pair(t)
	e.store.mu.Lock()
	g := e.store.games["570"]
	g.Favorite = true
	e.store.games["570"] = g
	e.store.mu.Unlock()
	if _, body := e.do(t, "GET", "/v1/games?favorite=true", tok, ""); len(body["games"].([]any)) != 1 {
		t.Errorf("provider favorite: %v", names(body))
	}
	e.do(t, "DELETE", "/v1/games/steam/570/favorite", tok, "")
	if _, body := e.do(t, "GET", "/v1/games?favorite=true", tok, ""); len(body["games"].([]any)) != 0 {
		t.Errorf("mark must win over the provider: %v", names(body))
	}
}
