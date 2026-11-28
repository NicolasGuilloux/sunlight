package metadata

import (
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/custom"
)

// stopwords do not count when comparing names.
var stopwords = map[string]bool{"the": true, "a": true, "an": true, "of": true, "and": true, "s": true}

// tokens splits a name into comparable words: lower case, accents folded,
// punctuation dropped ("The Legend of Zelda: Tears of the Kingdom" and
// "legend zelda tears kingdom" give the same words).
func tokens(name string) []string {
	name = strings.NewReplacer("&", " and ", "+", " plus ").Replace(name)
	var out []string
	for _, t := range strings.Split(custom.Slug(name), "-") {
		if t != "" && !stopwords[t] {
			out = append(out, t)
		}
	}
	return out
}

// SameName reports whether two names designate the same game exactly
// (same words, ignoring case, accents, punctuation and stopwords).
func SameName(a, b string) bool {
	ta, tb := tokens(a), tokens(b)
	if len(ta) == 0 || len(ta) != len(tb) {
		return false
	}
	for i := range ta {
		if ta[i] != tb[i] {
			return false
		}
	}
	return true
}

// Matches reports whether the candidate name is the game the user named:
// the same words, or the query with one missing word of the full title
// ("Zelda Echoes of Wisdom" for "The Legend of Zelda: Echoes of Wisdom")
// when the query has at least three words. A missing number never matches:
// it is another game of the series.
func Matches(query, candidate string) bool {
	if SameName(query, candidate) {
		return true
	}
	q, c := tokens(query), tokens(candidate)
	if len(q) < 3 || len(c) != len(q)+1 {
		return false
	}
	have := map[string]int{}
	for _, t := range c {
		have[t]++
	}
	for _, t := range q {
		if have[t] == 0 {
			return false
		}
		have[t]--
	}
	for t, n := range have {
		if n > 0 && isNumber(t) {
			return false
		}
	}
	return true
}

func isNumber(t string) bool {
	if t == "" {
		return false
	}
	for _, r := range t {
		if r < '0' || r > '9' {
			switch t {
			case "ii", "iii", "iv", "v", "vi", "vii", "viii", "ix", "x", "xi", "xii":
				return true
			}
			return false
		}
	}
	return true
}

// nameKey is the cache key part of a name lookup.
func nameKey(name, platform string) string {
	k := strings.Join(tokens(name), "-")
	if k == "" {
		return ""
	}
	if platform != "" {
		k += "@" + custom.Slug(platform)
	}
	return k
}
