package steam

import (
	"fmt"
	"strings"
)

// PathMapper rewrites path prefixes. It is needed when Sunlight runs in a
// sidecar container that mounts the Steam libraries at different paths than
// the steam-headless container (libraryfolders.vdf stores the paths Steam sees).
type PathMapper struct {
	rules []pathRule
}

type pathRule struct{ from, to string }

// ParsePathMap parses "from=to" rules, e.g. "/mnt/games=/data/games".
func ParsePathMap(specs []string) (PathMapper, error) {
	var pm PathMapper
	for _, s := range specs {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		from, to, ok := strings.Cut(s, "=")
		if !ok || from == "" || to == "" {
			return pm, fmt.Errorf("invalid path map %q, want FROM=TO", s)
		}
		pm.rules = append(pm.rules, pathRule{strings.TrimRight(from, `/\`), strings.TrimRight(to, `/\`)})
	}
	return pm, nil
}

// Map applies the first matching rule (on a path-component boundary).
func (pm PathMapper) Map(p string) string {
	for _, r := range pm.rules {
		if p == r.from {
			return r.to
		}
		if strings.HasPrefix(p, r.from) {
			rest := p[len(r.from):]
			if rest[0] == '/' || rest[0] == '\\' {
				return r.to + rest
			}
		}
	}
	return p
}
