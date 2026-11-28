package provider

import (
	"sort"
	"strings"
)

// Filter selects games in Registry.Games.
type Filter struct {
	Provider   string
	Installed  *bool
	Categories []string // every category must match (case-insensitive)
	Tags       []string // every tag must match (case-insensitive)
	Query      string   // substring of the name (case-insensitive)
}

// Match reports whether g passes the filter (the provider is checked by the
// registry before listing).
func (f Filter) Match(g Game) bool {
	if f.Installed != nil && g.Installed != *f.Installed {
		return false
	}
	if f.Query != "" && !strings.Contains(strings.ToLower(g.Name), strings.ToLower(strings.TrimSpace(f.Query))) {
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
