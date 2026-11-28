package steam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// Categories and tags of Steam games:
//
//   - categories are the store genres ("Action", "RPG");
//   - tags are the store features ("Single-player", "Full controller support")
//     followed by the user's collections, "Favorites" and "Hidden", read from
//     the local Steam files.
//
// The store part comes from the cached appdetails responses (see Details).
// Games whose details were never fetched are queued and fetched in the
// background, one at a time, in the default language, so a large library fills
// in over a few minutes without hitting the store rate limit; every update
// publishes events.MetadataUpdated.

// facet is the store part of a game's classification.
type facet struct {
	categories []string
	features   []string
}

type tagState struct {
	mu      sync.Mutex
	facets  map[uint32]facet
	tried   map[uint32]bool // loaded from disk or queued
	queue   chan uint32
	colls   map[uint32][]string
	collKey string // files and mtimes the collections were read from
}

func (s *Provider) tagsInit() *tagState {
	s.tagOnce.Do(func() {
		s.tags = &tagState{facets: map[uint32]facet{}, tried: map[uint32]bool{}, queue: make(chan uint32, 8192)}
	})
	return s.tags
}

// classify fills Categories and Tags of games, queueing the games whose store
// details are unknown.
func (s *Provider) classify(games []*provider.Game, installedFirst func(uint32) bool) {
	t := s.tagsInit()
	colls := s.collections()
	var missing []uint32
	t.mu.Lock()
	for _, g := range games {
		f, ok := t.facets[g.SteamAppID]
		if !ok && !t.tried[g.SteamAppID] {
			t.tried[g.SteamAppID] = true
			if d, found := s.cachedDetails(g.SteamAppID, s.cfg.Language); found {
				f = facet{categories: d.Genres, features: d.Features}
				t.facets[g.SteamAppID] = f
				ok = true
			} else {
				missing = append(missing, g.SteamAppID)
			}
		}
		g.Categories = provider.Labels(f.categories)
		g.Tags = provider.Labels(f.features, colls[g.SteamAppID])
		// The built-in collections are the user's marks until a client
		// sets its own through Sunlight (provider.MarkView).
		g.Favorite = slices.Contains(colls[g.SteamAppID], TagFavorites)
		g.Hidden = slices.Contains(colls[g.SteamAppID], TagHidden)
	}
	t.mu.Unlock()
	if s.cfg.Cache == nil || s.cfg.BackgroundDetails < 0 {
		return
	}
	// Installed games first: they are the ones people browse.
	sort.SliceStable(missing, func(i, j int) bool { return installedFirst(missing[i]) && !installedFirst(missing[j]) })
	for _, id := range missing {
		select {
		case t.queue <- id:
		default: // full: the next listing queues it again
			t.mu.Lock()
			delete(t.tried, id)
			t.mu.Unlock()
		}
	}
}

// cachedDetails reads the details cache whatever its age: an old genre list
// is better than none.
func (s *Provider) cachedDetails(appid uint32, lang string) (provider.Details, bool) {
	if s.cfg.Cache == nil {
		return provider.Details{}, false
	}
	var d provider.Details
	_, ok := s.cfg.Cache.Get(detailsKey(appid, SteamLanguage(lang)), 0, &d)
	return d, ok
}

func detailsKey(appid uint32, steamLang string) string {
	return fmt.Sprintf("steam-store/%d.%s", appid, steamLang)
}

// rememberFacet updates the in-memory classification after a details fetch in
// the default language and tells clients when it changed.
func (s *Provider) rememberFacet(appid uint32, lang string, d provider.Details) {
	if SteamLanguage(lang) != SteamLanguage(s.cfg.Language) {
		return
	}
	t := s.tagsInit()
	f := facet{categories: d.Genres, features: d.Features}
	t.mu.Lock()
	old, had := t.facets[appid]
	t.facets[appid] = f
	t.tried[appid] = true
	t.mu.Unlock()
	if !had || strings.Join(old.categories, "\x00") != strings.Join(f.categories, "\x00") ||
		strings.Join(old.features, "\x00") != strings.Join(f.features, "\x00") {
		s.cfg.Events.Publish(events.MetadataUpdated, events.GameRef{
			Provider: ProviderID, ID: strconv.FormatUint(uint64(appid), 10),
		})
	}
}

// runDetailsQueue fetches queued store details until ctx is cancelled.
func (s *Provider) runDetailsQueue(ctx context.Context) {
	t := s.tagsInit()
	delay := s.cfg.BackgroundDetails
	if delay == 0 {
		delay = 1500 * time.Millisecond // about 200 requests per 5 minutes
	}
	for {
		var appid uint32
		select {
		case <-ctx.Done():
			return
		case appid = <-t.queue:
		}
		wait := delay
		_, err := s.Details(ctx, strconv.FormatUint(uint64(appid), 10), s.cfg.Language)
		switch {
		case err == nil, errors.Is(err, provider.ErrNotFound):
			if errors.Is(err, provider.ErrNotFound) {
				// Delisted: remember there is nothing to fetch.
				t.mu.Lock()
				t.facets[appid] = facet{}
				t.mu.Unlock()
			}
		case ctx.Err() != nil:
			return
		default:
			s.log.Warn("steam store details (background)", "appid", appid, "err", err)
			if strings.Contains(err.Error(), "HTTP 429") || strings.Contains(err.Error(), "HTTP 403") {
				wait = 5 * time.Minute
			}
			t.mu.Lock()
			delete(t.tried, appid) // retry on a later listing
			t.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// ---------------------------------------------------------------------------
// User collections

// collections returns the user's collections per app (tag names), re-read
// when the files change.
func (s *Provider) collections() map[uint32][]string {
	t := s.tagsInit()
	user, err := CurrentUser(s.cfg.Root, s.cfg.SteamID64)
	if err != nil || user.AccountID() == "" {
		return nil
	}
	base := filepath.Join(s.cfg.Root, "userdata", user.AccountID())
	cloud := filepath.Join(base, "config", "cloudstorage", "cloud-storage-namespace-1.json")
	shared := filepath.Join(base, "7", "remote", "sharedconfig.vdf")
	key := fileKey(cloud) + "|" + fileKey(shared)
	t.mu.Lock()
	if key == t.collKey {
		c := t.colls
		t.mu.Unlock()
		return c
	}
	t.mu.Unlock()
	colls, err := ReadCloudCollections(cloud)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log.Debug("steam collections", "file", cloud, "err", err)
		}
		// Older clients keep tags in sharedconfig.vdf.
		colls, err = ReadSharedConfigTags(shared)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Debug("steam collections", "file", shared, "err", err)
		}
	}
	t.mu.Lock()
	t.colls, t.collKey = colls, key
	t.mu.Unlock()
	return colls
}

func fileKey(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return p + "@" + fi.ModTime().UTC().Format(time.RFC3339Nano)
}

// Names of the built-in collections.
const (
	TagFavorites = "Favorites"
	TagHidden    = "Hidden"
)

// ReadCloudCollections reads the collections of the current Steam library
// (userdata/<id>/config/cloudstorage/cloud-storage-namespace-1.json): a JSON
// array of [key, entry] pairs, where "user-collections.*" entries hold a JSON
// string {"id", "name", "added": [appids], "removed": [appids]}. Dynamic
// collections (a filter instead of a list) cannot be evaluated here and are
// skipped.
func ReadCloudCollections(path string) (map[uint32][]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pairs [][]json.RawMessage
	if err := json.Unmarshal(b, &pairs); err != nil {
		return nil, fmt.Errorf("cloud storage: %w", err)
	}
	type entry struct {
		Key       string `json:"key"`
		Value     string `json:"value"`
		IsDeleted bool   `json:"is_deleted"`
	}
	type collection struct {
		ID         string          `json:"id"`
		Name       string          `json:"name"`
		Added      []uint32        `json:"added"`
		Removed    []uint32        `json:"removed"`
		FilterSpec json.RawMessage `json:"filterSpec"`
	}
	out := map[uint32][]string{}
	for _, p := range pairs {
		if len(p) != 2 {
			continue
		}
		var e entry
		if json.Unmarshal(p[1], &e) != nil || e.IsDeleted || !strings.HasPrefix(e.Key, "user-collections.") || e.Value == "" {
			continue
		}
		var c collection
		if json.Unmarshal([]byte(e.Value), &c) != nil {
			continue
		}
		name := strings.TrimSpace(c.Name)
		switch c.ID {
		case "favorite":
			name = TagFavorites
		case "hidden":
			name = TagHidden
		}
		if name == "" || (len(c.FilterSpec) > 0 && string(c.FilterSpec) != "null" && len(c.Added) == 0) {
			continue
		}
		removed := map[uint32]bool{}
		for _, id := range c.Removed {
			removed[id] = true
		}
		for _, id := range c.Added {
			if !removed[id] {
				out[id] = provider.Labels(out[id], []string{name})
			}
		}
	}
	return out, nil
}

// ReadSharedConfigTags reads the categories of older Steam clients
// (userdata/<id>/7/remote/sharedconfig.vdf, apps/<appid>/tags and Hidden).
func ReadSharedConfigTags(path string) (map[uint32][]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := vdf.ParseBytes(b)
	if err != nil {
		return nil, err
	}
	apps := doc.Get("UserRoamingConfigStore", "Software", "Valve", "Steam", "apps")
	if apps == nil {
		apps = doc.Get("UserLocalConfigStore", "Software", "Valve", "Steam", "apps")
	}
	out := map[uint32][]string{}
	if apps == nil {
		return out, nil
	}
	for _, app := range apps.Children {
		id, err := strconv.ParseUint(app.Key, 10, 32)
		if err != nil {
			continue
		}
		var names []string
		if tags := app.Child("tags"); tags != nil {
			for _, t := range tags.Children {
				n := t.Value
				if strings.EqualFold(n, "favorite") {
					n = TagFavorites
				}
				names = append(names, n)
			}
		}
		if app.String("Hidden") == "1" {
			names = append(names, TagHidden)
		}
		if len(names) > 0 {
			out[uint32(id)] = provider.Labels(names)
		}
	}
	return out, nil
}
