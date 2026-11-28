package steam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/cache"
	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

const cloudStorage = `[
 ["user-collections.favorite", {"key":"user-collections.favorite","timestamp":1,"value":"{\"id\":\"favorite\",\"name\":\"\",\"added\":[570,620],\"removed\":[620]}"}],
 ["user-collections.hidden", {"key":"user-collections.hidden","timestamp":1,"value":"{\"id\":\"hidden\",\"name\":\"\",\"added\":[228980],\"removed\":[]}"}],
 ["user-collections.uc-abc", {"key":"user-collections.uc-abc","timestamp":2,"value":"{\"id\":\"uc-abc\",\"name\":\"Couch co-op\",\"added\":[570,1145360],\"removed\":[]}"}],
 ["user-collections.uc-dyn", {"key":"user-collections.uc-dyn","timestamp":2,"value":"{\"id\":\"uc-dyn\",\"name\":\"Dynamic\",\"filterSpec\":{\"nFormatVersion\":2}}"}],
 ["user-collections.uc-old", {"key":"user-collections.uc-old","timestamp":3,"is_deleted":true}],
 ["showcases.x", {"key":"showcases.x","value":"{}"}]
]`

func TestReadCloudCollections(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(p, []byte(cloudStorage), 0o644)
	got, err := ReadCloudCollections(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint32][]string{
		570:     {"Favorites", "Couch co-op"},
		228980:  {"Hidden"},
		1145360: {"Couch co-op"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("collections %v", got)
	}
}

func TestReadSharedConfigTags(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sharedconfig.vdf")
	os.WriteFile(p, []byte(`"UserRoamingConfigStore" { "Software" { "Valve" { "Steam" { "apps" {
		"570" { "tags" { "0" "favorite" "1" "MOBA" } }
		"620" { "Hidden" "1" }
		"730" { "LastPlayed" "1" }
	} } } } }`), 0o644)
	got, err := ReadSharedConfigTags(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := (map[uint32][]string{570: {"Favorites", "MOBA"}, 620: {"Hidden"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("tags %v", got)
	}
}

func TestGamesCategoriesAndTags(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		id := r.URL.Query().Get("appids")
		if id == "570" {
			w.Write([]byte(appDetails570))
			return
		}
		w.Write([]byte(`{"` + id + `":{"success":false}}`))
	}))
	defer srv.Close()

	s, _, in := newTestProvider(t, true)
	s.cfg.StoreAPIBase = srv.URL
	s.cfg.Cache = &cache.Dir{Path: t.TempDir()}
	s.cfg.Language = "fr"
	s.cfg.BackgroundDetails = time.Millisecond
	b := events.NewBroker()
	s.cfg.Events = b
	evs, cancelSub := b.Subscribe(16)
	defer cancelSub()

	// The test install's last user is 76561197960287930 (account 22202).
	dir := filepath.Join(in.Root, "userdata", "22202", "config", "cloudstorage")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "cloud-storage-namespace-1.json"), []byte(cloudStorage), 0o644)

	byID := func() map[string]provider.Game {
		games, err := s.Games(context.Background(), provider.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]provider.Game{}
		for _, g := range games {
			m[g.ID] = g
		}
		return m
	}
	g := byID()["570"]
	if len(g.Categories) != 0 || !reflect.DeepEqual(g.Tags, []string{"Favorites", "Couch co-op"}) {
		t.Fatalf("before details: %v %v", g.Categories, g.Tags)
	}
	if !g.Favorite || g.Hidden || byID()["620"].Favorite {
		t.Errorf("favorite from the Favorites collection: %+v", g)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.runDetailsQueue(ctx)
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-evs:
			if ev.Type != events.MetadataUpdated || ev.Data.(events.GameRef).ID != "570" {
				continue
			}
		case <-timeout:
			t.Fatal("no metadata.updated event")
		}
		break
	}
	g = byID()["570"]
	if !reflect.DeepEqual(g.Categories, []string{"Action", "Stratégie"}) {
		t.Errorf("categories %v", g.Categories)
	}
	if want := []string{"Multijoueur", "Compatibilité contrôleur complète", "Favorites", "Couch co-op"}; !reflect.DeepEqual(g.Tags, want) {
		t.Errorf("tags %v", g.Tags)
	}
	// Details were fetched in the default language and cached: the game page
	// does not ask the store again.
	n := calls.Load()
	if _, err := s.Details(context.Background(), "570", "fr"); err != nil || calls.Load() != n {
		t.Errorf("details not reused from the background fetch (%v)", err)
	}
	if strings.Contains(strings.Join(byID()["620"].Tags, ","), "Favorites") {
		t.Error("removed favorite still tagged")
	}
}
