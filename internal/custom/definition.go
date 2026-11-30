// Package custom implements providers described by data instead of code:
// a JSON definition lists games by hand and/or scans folders for files
// (ROMs), and says which command starts a game.
//
// Three things use it:
//   - the "custom" provider, where the user adds games by hand (web UI, MCP);
//   - typed providers that fill a definition with defaults for a known
//     program, such as Lichii (internal/lichii);
//   - providers written and sent by an AI through the MCP server.
//
// Definitions live in <data-dir>/providers/<id>.json.
package custom

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// ManualID is the provider that holds the games added by hand.
const ManualID = "custom"

// Definition describes a custom provider.
type Definition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Type selects defaults for a known program ("lichii"). Empty for a
	// plain definition.
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	// Disabled keeps the definition without listing its games.
	Disabled bool `json:"disabled,omitempty"`

	// Executable is the program games run with (an emulator). Commands
	// reference it as {exe}.
	Executable string `json:"executable,omitempty"`
	// Command starts a game. Placeholders: {exe}, {path} (the game file),
	// {file}, {stem}, {dir}, {name}, {id}, {platform} and, from the Sunshine
	// stream, {width}, {height}, {fps}, {hdr}, {resolution}. Without Shell,
	// the template is split into arguments (quotes group words) and
	// placeholders never split an argument. With Shell, it runs with
	// `sh -c` (`cmd /C` on Windows) and placeholder values are quoted.
	Command    string            `json:"command,omitempty"`
	Shell      bool              `json:"shell,omitempty"`
	WorkingDir string            `json:"working_dir,omitempty"`
	Env        map[string]string `json:"env,omitempty"`

	// Platform, Categories and Tags apply to every game.
	Platform   string   `json:"platform,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Tags       []string `json:"tags,omitempty"`

	// Scan lists folders searched for game files.
	Scan []ScanRoot `json:"scan,omitempty"`
	// Games are listed by hand. An entry with the id of a scanned game
	// overrides it.
	Games []Entry `json:"games,omitempty"`
	// Hidden game ids are not listed.
	Hidden []string `json:"hidden,omitempty"`
	// SteamShortcutArt uses the artwork Steam ROM Manager (or the user)
	// gave to a Steam shortcut pointing at the same file.
	SteamShortcutArt *bool `json:"steam_shortcut_art,omitempty"`
	// Ready says when a game counts as on screen (game.ready) for every
	// game of the provider; entries can replace it. Default: a full screen
	// window of the game.
	Ready *provider.ReadyConfig `json:"ready,omitempty"`
}

// ScanRoot is a folder searched for game files.
type ScanRoot struct {
	Path string `json:"path"`
	// Label names the folder ("Switch 2"); it is added to the categories.
	Label      string   `json:"label,omitempty"`
	Platform   string   `json:"platform,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	// Extensions of game files, with the dot (".iso"). Required.
	Extensions []string `json:"extensions,omitempty"`
	// Recursive searches subfolders (default true).
	Recursive *bool `json:"recursive,omitempty"`
	// Exclude is a regular expression on file names to skip.
	Exclude string `json:"exclude,omitempty"`
	// SkipUpdates drops update and DLC files ("[v65536]", "Update", "DLC").
	SkipUpdates *bool `json:"skip_updates,omitempty"`
	// CleanNames turns "Metroid Dread V2.1.0 Eur SuperXCi - CLC.xci" into
	// "Metroid Dread".
	CleanNames *bool `json:"clean_names,omitempty"`
}

// Entry is a game listed by hand.
type Entry struct {
	ID   string `json:"id,omitempty"` // default: from the name
	Name string `json:"name"`
	// Path is the game file, for {path} in the provider command.
	Path string `json:"path,omitempty"`
	// Command overrides the provider command (same placeholders).
	Command     string            `json:"command,omitempty"`
	Shell       *bool             `json:"shell,omitempty"` // default: the provider's
	WorkingDir  string            `json:"working_dir,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Platform    string            `json:"platform,omitempty"`
	Categories  []string          `json:"categories,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Description string            `json:"description,omitempty"`
	Developers  []string          `json:"developers,omitempty"`
	Publishers  []string          `json:"publishers,omitempty"`
	ReleaseDate string            `json:"release_date,omitempty"`
	// SteamAppID gives SteamGridDB an exact match for the artwork.
	SteamAppID uint32 `json:"steam_appid,omitempty"`
	// IGDBID pins the IGDB game used for the metadata (igdb.com/games/...
	// pages show it; otherwise the game is searched by name).
	IGDBID uint64 `json:"igdb_id,omitempty"`
	// SteamGridDBID pins the SteamGridDB game used for the artwork
	// (steamgriddb.com/game/... pages show it; otherwise found by
	// steam_appid, then by name). A choice made on the Artwork page wins.
	SteamGridDBID int `json:"steamgriddb_id,omitempty"`
	// Artwork values are URLs or absolute paths of local images.
	Artwork provider.Artwork `json:"artwork,omitzero"`
	// Ready replaces the provider's ready detection for this game.
	Ready *provider.ReadyConfig `json:"ready,omitempty"`
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// Bool returns a pointer to b, for the optional flags.
func Bool(b bool) *bool { return &b }

var placeholderRE = regexp.MustCompile(`\{([a-z_]+)\}`)

var knownPlaceholders = map[string]bool{
	"exe": true, "path": true, "file": true, "stem": true, "dir": true, "name": true, "id": true, "platform": true,
	"width": true, "height": true, "fps": true, "hdr": true, "resolution": true, "app_name": true,
}

// Validate checks d and returns the problems that make it unusable.
// reserved reports provider ids that belong to built-in providers.
func (d *Definition) Validate(reserved func(string) bool) error {
	var errs []error
	if !provider.ValidID(d.ID) {
		errs = append(errs, fmt.Errorf("id %q: want 1-32 lowercase letters, digits and dashes", d.ID))
	} else if reserved != nil && reserved(d.ID) {
		errs = append(errs, fmt.Errorf("id %q belongs to a built-in provider", d.ID))
	}
	if strings.TrimSpace(d.Name) == "" {
		errs = append(errs, errors.New("name is required"))
	}
	checkTemplate := func(what, t string) {
		for _, m := range placeholderRE.FindAllStringSubmatch(t, -1) {
			if !knownPlaceholders[m[1]] {
				errs = append(errs, fmt.Errorf("%s: unknown placeholder {%s}", what, m[1]))
			}
		}
	}
	checkTemplate("command", d.Command)
	if d.Ready != nil {
		if err := d.Ready.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("ready: %w", err))
		}
	}
	for i, r := range d.Scan {
		where := fmt.Sprintf("scan[%d]", i)
		if !filepath.IsAbs(r.Path) {
			errs = append(errs, fmt.Errorf("%s: path %q must be absolute", where, r.Path))
		}
		if len(r.Extensions) == 0 {
			errs = append(errs, fmt.Errorf("%s: extensions are required (for example [\".iso\"])", where))
		}
		for _, e := range r.Extensions {
			if !strings.HasPrefix(e, ".") || strings.ContainsAny(e, `/\`) {
				errs = append(errs, fmt.Errorf("%s: extension %q must start with a dot", where, e))
			}
		}
		if r.Exclude != "" {
			if _, err := regexp.Compile(r.Exclude); err != nil {
				errs = append(errs, fmt.Errorf("%s: exclude: %v", where, err))
			}
		}
	}
	seen := map[string]bool{}
	for i, e := range d.Games {
		where := fmt.Sprintf("games[%d]", i)
		if strings.TrimSpace(e.Name) == "" {
			errs = append(errs, fmt.Errorf("%s: name is required", where))
			continue
		}
		id := e.ID
		if id == "" {
			id = Slug(e.Name)
		}
		if !provider.ValidID(id) && !validGameID(id) {
			errs = append(errs, fmt.Errorf("%s: id %q: want lowercase letters, digits and dashes", where, id))
		}
		if seen[id] {
			errs = append(errs, fmt.Errorf("%s: duplicate id %q", where, id))
		}
		if e.Ready != nil {
			if err := e.Ready.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("%s: ready: %w", where, err))
			}
		}
		seen[id] = true
		checkTemplate(where+".command", e.Command)
		if e.Command == "" && d.Command == "" {
			errs = append(errs, fmt.Errorf("%s (%s): no command, and the provider has none", where, e.Name))
		}
		if e.Path != "" && !filepath.IsAbs(e.Path) {
			errs = append(errs, fmt.Errorf("%s: path %q must be absolute", where, e.Path))
		}
		if e.SteamGridDBID < 0 {
			errs = append(errs, fmt.Errorf("%s: steamgriddb_id must be positive", where))
		}
		if err := checkArtwork(e.Artwork); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", where, err))
		}
	}
	return errors.Join(errs...)
}

func checkArtwork(a provider.Artwork) error {
	for _, k := range provider.ArtworkKinds {
		v := a.Get(k)
		if v == "" || strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://") {
			continue
		}
		if !filepath.IsAbs(v) {
			return fmt.Errorf("artwork %q: want an http(s) URL or an absolute file path", v)
		}
	}
	return nil
}

var gameIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,95}$`)

func validGameID(id string) bool { return gameIDRE.MatchString(id) }

// Slug turns a name into an id: "Zelda: Tears of the Kingdom" ->
// "zelda-tears-of-the-kingdom".
func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if f, ok := fold[r]; ok {
			b.WriteString(f)
			dash = false
			continue
		}
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			dash = false
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	s := strings.TrimRight(b.String(), "-")
	if len(s) > 80 {
		s = strings.TrimRight(s[:80], "-")
	}
	if s == "" {
		s = "game"
	}
	return s
}

// fold maps the accented Latin letters of game names to ASCII.
var fold = func() map[rune]string {
	m := map[rune]string{'æ': "ae", 'œ': "oe", 'ß': "ss", 'ø': "o", 'ł': "l", 'đ': "d", 'þ': "th"}
	for base, letters := range map[string]string{
		"a": "àáâãäåāăą", "c": "çćĉċč", "e": "èéêëēĕėęě", "i": "ìíîïĩīĭįı", "n": "ñńņňŉ",
		"o": "òóôõöōŏő", "u": "ùúûüũūŭůűų", "y": "ýÿŷ", "z": "źżž", "s": "śŝşš", "g": "ĝğġģ", "r": "ŕŗř",
	} {
		for _, r := range letters {
			m[r] = base
		}
	}
	return m
}()
