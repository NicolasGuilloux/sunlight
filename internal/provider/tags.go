package provider

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// Filter selects games in Registry.Games.
type Filter struct {
	Provider   string
	Installed  *bool
	Categories []string // every category must match (case-insensitive)
	Tags       []string // every tag must match (case-insensitive)
	Query      string   // substring of the name (case-insensitive)
	Played     *bool    // has a last_played date or play time
	States     []State  // any of these states (empty: all)
	Favorite   *bool
	Hidden     *bool
	// Kind is KindGame (also when empty), KindShortcut or KindAll.
	Kind string
}

// KindAll in Filter.Kind lists games and shortcuts.
const KindAll = "all"

// ValidKind reports whether k can be a Filter.Kind.
func ValidKind(k string) bool {
	return k == "" || k == KindGame || k == KindShortcut || k == KindAll
}

// Match reports whether g passes the filter (the provider is checked by the
// registry before listing).
func (f Filter) Match(g Game) bool {
	switch f.Kind {
	case KindAll:
	case KindShortcut:
		if g.Kind != KindShortcut {
			return false
		}
	default:
		if g.Kind == KindShortcut {
			return false
		}
	}
	if f.Installed != nil && g.Installed != *f.Installed {
		return false
	}
	if f.Query != "" && !strings.Contains(strings.ToLower(g.Name), strings.ToLower(strings.TrimSpace(f.Query))) {
		return false
	}
	if f.Played != nil && g.Played() != *f.Played {
		return false
	}
	if f.Favorite != nil && g.Favorite != *f.Favorite {
		return false
	}
	if f.Hidden != nil && g.Hidden != *f.Hidden {
		return false
	}
	if len(f.States) > 0 && !slices.Contains(f.States, g.State) {
		return false
	}
	return hasAll(g.Categories, f.Categories) && hasAll(g.Tags, f.Tags)
}

func hasAll(have, want []string) bool {
	for _, w := range want {
		found := false
		for _, h := range have {
			if strings.EqualFold(h, w) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Count is a category or tag with its number of games.
type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Facets counts the categories and tags of games, most used first.
func Facets(games []Game) (categories, tags []Count) {
	return countLabels(games, func(g Game) []string { return g.Categories }),
		countLabels(games, func(g Game) []string { return g.Tags })
}

func countLabels(games []Game, labels func(Game) []string) []Count {
	counts := map[string]int{}
	display := map[string]string{}
	for _, g := range games {
		seen := map[string]bool{}
		for _, l := range labels(g) {
			k := strings.ToLower(l)
			if l == "" || seen[k] {
				continue
			}
			seen[k] = true
			counts[k]++
			if _, ok := display[k]; !ok {
				display[k] = l
			}
		}
	}
	out := make([]Count, 0, len(counts))
	for k, n := range counts {
		out = append(out, Count{Name: display[k], Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// Labels merges label lists, dropping empty and duplicate (case-insensitive)
// entries and keeping the first spelling. Providers use it to build Tags.
func Labels(lists ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range lists {
		for _, s := range l {
			s = strings.TrimSpace(s)
			k := strings.ToLower(s)
			if s == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, s)
		}
	}
	return out
}

// Played reports whether the game was ever played, as far as the provider or
// Sunlight's history know.
func (g Game) Played() bool {
	return g.LastPlayed != nil || g.PlaytimeMinutes > 0 || g.Activity != nil
}

// Sort orders for SortGames.
const (
	SortName     = "name"     // A-Z (the default order of Registry.Games)
	SortRecent   = "recent"   // last played first, never played last (by name)
	SortPlaytime = "playtime" // most played first
	SortSize     = "size"     // largest on disk first
	SortAdded    = "updated"  // last installed or updated first (last_updated)
)

// ValidSort reports whether s is a known sort order.
func ValidSort(s string) bool {
	switch s {
	case SortName, SortRecent, SortPlaytime, SortSize, SortAdded:
		return true
	}
	return false
}

// SortGames reorders games (sorted by name) by key; ties keep the name
// order.
func SortGames(games []Game, key string) {
	var less func(a, b Game) int
	timeDesc := func(a, b *time.Time) int {
		switch {
		case a == nil && b == nil:
			return 0
		case a == nil:
			return 1
		case b == nil:
			return -1
		}
		return b.Compare(*a)
	}
	switch key {
	case SortRecent:
		less = func(a, b Game) int { return timeDesc(a.LastPlayed, b.LastPlayed) }
	case SortAdded:
		less = func(a, b Game) int { return timeDesc(a.LastUpdated, b.LastUpdated) }
	case SortPlaytime:
		less = func(a, b Game) int { return cmpDesc(a.PlaytimeMinutes, b.PlaytimeMinutes) }
	case SortSize:
		less = func(a, b Game) int { return cmpDesc(a.SizeOnDisk, b.SizeOnDisk) }
	default:
		return
	}
	slices.SortStableFunc(games, less)
}

func cmpDesc(a, b int64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}
