package custom

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Env is what providers need from the machine.
type Env struct {
	Home      string // home of the user Sunlight runs as
	SteamRoot string // for Steam shortcut artwork (optional)
	Log       *slog.Logger
}

// Hooks let a typed provider (Lichii) add what only it knows.
type Hooks struct {
	// Decorate completes a game (play time...). path is the game file, if
	// any; titleID comes from the file name.
	Decorate func(g *provider.Game, path, titleID string)
	// Status adds entries to the provider status in /v1/system.
	Status func() map[string]any
}

// rescanAfter is how long a scan result is reused.
const rescanAfter = 30 * time.Second

// Provider serves the games of a Definition.
type Provider struct {
	def   Definition
	hooks Hooks
	env   Env
	art   *shortcutIndex

	mu       sync.Mutex
	scanned  time.Time
	games    []built
	roots    []rootStatus
	warnings []string
}

type built struct {
	game  provider.Game
	entry *Entry
	item  *Item
}

type rootStatus struct {
	Path  string `json:"path"`
	Label string `json:"label,omitempty"`
	Games int    `json:"games"`
	Error string `json:"error,omitempty"`
}

// New returns the provider of a validated definition.
func New(def Definition, env Env, hooks Hooks) *Provider {
	if env.Log == nil {
		env.Log = slog.Default()
	}
	p := &Provider{def: def, env: env, hooks: hooks}
	if boolOr(def.SteamShortcutArt, false) && env.SteamRoot != "" {
		p.art = &shortcutIndex{root: env.SteamRoot}
	}
	return p
}

func (p *Provider) ID() string   { return p.def.ID }
func (p *Provider) Name() string { return p.def.Name }

// Editable: games can be added by hand to any custom provider.
func (p *Provider) Editable() bool { return true }

// Definition returns the definition the provider runs.
func (p *Provider) Definition() Definition { return p.def }

// Warnings returns the problems of the last scan.
func (p *Provider) Warnings() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.warnings...)
}

func (p *Provider) Games(ctx context.Context, opts provider.ListOptions) ([]provider.Game, error) {
	list := p.list(opts.Refresh)
	hidden := map[string]bool{}
	for _, id := range p.def.Hidden {
		hidden[id] = true
	}
	out := make([]provider.Game, 0, len(list))
	for _, b := range list {
		if !hidden[b.game.ID] {
			out = append(out, b.game)
		}
	}
	return out, nil
}

func (p *Provider) Game(ctx context.Context, id string) (provider.Game, error) {
	b, err := p.find(id)
	if err != nil {
		return provider.Game{}, err
	}
	return b.game, nil
}

func (p *Provider) find(id string) (built, error) {
	for _, refresh := range []bool{false, true} {
		for _, b := range p.list(refresh) {
			if b.game.ID == id {
				return b, nil
			}
		}
	}
	return built{}, fmt.Errorf("%w: %s/%s", provider.ErrNotFound, p.def.ID, id)
}

// list returns the games, rescanning when the last scan is old.
func (p *Provider) list(refresh bool) []built {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !refresh && !p.scanned.IsZero() && time.Since(p.scanned) < rescanAfter {
		return p.games
	}
	p.games, p.roots, p.warnings = p.build()
	p.scanned = time.Now()
	return p.games
}

func (p *Provider) build() ([]built, []rootStatus, []string) {
	d := p.def
	if d.Disabled {
		return nil, nil, nil
	}
	var warnings []string
	if d.Executable != "" && !executableExists(d.Executable) {
		warnings = append(warnings, fmt.Sprintf("executable %s not found", d.Executable))
	}
	var out []built
	byID := map[string]int{}
	taken := func(id string) bool { _, dup := byID[id]; return dup }
	add := func(b built, base string, alt ...string) {
		id := base
		if taken(id) {
			// Same name in two folders: "metroid-dread-switch-2".
			for _, a := range alt {
				if a != "" && !taken(base+"-"+Slug(a)) {
					id = base + "-" + Slug(a)
					break
				}
			}
		}
		for n := 2; taken(id); n++ {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		b.game.ID = id
		byID[id] = len(out)
		out = append(out, b)
	}

	roots := make([]rootStatus, 0, len(d.Scan))
	for _, r := range d.Scan {
		st := rootStatus{Path: r.Path, Label: r.Label}
		items, warns, err := scanRoot(r)
		warnings = append(warnings, warns...)
		if err != nil {
			st.Error = err.Error()
			warnings = append(warnings, fmt.Sprintf("scan %s: %v", r.Path, err))
		}
		st.Games = len(items)
		roots = append(roots, st)
		for i := range items {
			it := items[i]
			g := p.baseGame(it.Name)
			g.Platform = first(r.Platform, d.Platform)
			g.Categories = provider.Labels(d.Categories, r.Categories, nonEmpty(r.Label))
			g.Tags = provider.Labels(d.Tags, r.Tags)
			g.SizeOnDisk = it.Size
			g.InstallDir = it.Path
			g.Library = r.Path
			g.LibraryLabel = first(r.Label, filepath.Base(r.Path))
			g.Artwork = p.art.artworkFor(it.Path)
			add(built{game: g, item: &it}, Slug(it.Name), r.Label, r.Platform)
		}
	}

	for i := range d.Games {
		e := d.Games[i]
		id := e.ID
		if id == "" {
			id = Slug(e.Name)
		}
		if at, ok := byID[id]; ok {
			// The entry completes a scanned game.
			b := out[at]
			b.entry = &e
			p.applyEntry(&b.game, e)
			out[at] = b
			continue
		}
		g := p.baseGame(e.Name)
		g.Platform = d.Platform
		g.Categories = provider.Labels(d.Categories)
		g.Tags = provider.Labels(d.Tags)
		if e.Path != "" {
			g.InstallDir = e.Path
			if st, err := os.Stat(e.Path); err == nil && st.Mode().IsRegular() {
				g.SizeOnDisk = st.Size()
			}
			g.Artwork = p.art.artworkFor(e.Path)
		}
		p.applyEntry(&g, e)
		g.ID = id
		byID[id] = len(out)
		out = append(out, built{game: g, entry: &e})
	}

	for i := range out {
		b := &out[i]
		if p.hooks.Decorate != nil {
			path, title := b.game.InstallDir, ""
			if b.item != nil {
				title = b.item.TitleID
			} else if path != "" {
				title = TitleID(filepath.Base(path))
			}
			p.hooks.Decorate(&b.game, path, title)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].game.Name) < strings.ToLower(out[j].game.Name)
	})
	return out, roots, warnings
}

func (p *Provider) baseGame(name string) provider.Game {
	return provider.Game{Provider: p.def.ID, Name: name, Installed: true, Owned: true, State: provider.StateInstalled}
}

func (p *Provider) applyEntry(g *provider.Game, e Entry) {
	g.Name = e.Name
	g.Editable = true
	if e.Platform != "" {
		g.Platform = e.Platform
	}
	g.Categories = provider.Labels(g.Categories, e.Categories)
	g.Tags = provider.Labels(g.Tags, e.Tags)
	if e.SteamAppID != 0 {
		g.SteamAppID = e.SteamAppID
	}
	if e.IGDBID != 0 {
		g.IGDBID = e.IGDBID
	}
	if e.SteamGridDBID != 0 {
		g.SteamGridDBID = e.SteamGridDBID
	}
	if e.Path != "" && g.InstallDir == "" {
		g.InstallDir = e.Path
	}
	g.Artwork = e.Artwork.Merge(g.Artwork)
}

func (p *Provider) Status(ctx context.Context) any {
	list := p.list(false)
	p.mu.Lock()
	st := map[string]any{
		"type":  first(p.def.Type, "custom"),
		"games": len(list),
	}
	if len(p.roots) > 0 {
		st["scan"] = p.roots
	}
	if len(p.warnings) > 0 {
		st["warnings"] = p.warnings
	}
	p.mu.Unlock()
	if p.def.Executable != "" {
		st["executable"] = p.def.Executable
		st["executable_found"] = executableExists(p.def.Executable)
	}
	if p.def.Disabled {
		st["disabled"] = true
	}
	if p.hooks.Status != nil {
		for k, v := range p.hooks.Status() {
			st[k] = v
		}
	}
	return st
}

// LaunchPlan builds the command of a game from the templates.
func (p *Provider) LaunchPlan(ctx context.Context, id string, env provider.SunshineEnv) (provider.LaunchPlan, error) {
	b, err := p.find(id)
	if err != nil {
		return provider.LaunchPlan{}, err
	}
	d := p.def
	tmpl, shell, dir := d.Command, d.Shell, d.WorkingDir
	vars := map[string]string{}
	for k, v := range d.Env {
		vars[k] = v
	}
	if e := b.entry; e != nil {
		if e.Command != "" {
			tmpl = e.Command
		}
		shell = boolOr(e.Shell, shell)
		if e.WorkingDir != "" {
			dir = e.WorkingDir
		}
		for k, v := range e.Env {
			vars[k] = v
		}
	}
	if strings.TrimSpace(tmpl) == "" {
		return provider.LaunchPlan{}, fmt.Errorf("%w: %s has no command", provider.ErrNotSupported, b.game.Name)
	}
	path := b.game.InstallDir
	values := map[string]string{
		"exe": d.Executable, "path": path, "name": b.game.Name, "id": b.game.ID, "platform": b.game.Platform,
	}
	if path != "" {
		values["file"] = filepath.Base(path)
		values["stem"] = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		values["dir"] = filepath.Dir(path)
	} else {
		values["file"], values["stem"], values["dir"] = "", "", ""
	}
	var argv []string
	if shell {
		argv = shellCommand(expandShell(tmpl, env, values))
	} else {
		argv = provider.ExpandArgs(tmpl, env, values)
	}
	if len(argv) == 0 {
		return provider.LaunchPlan{}, fmt.Errorf("%w: the command of %s is empty once expanded", provider.ErrNotSupported, b.game.Name)
	}
	return provider.LaunchPlan{
		Name:    b.game.Name,
		Command: argv,
		Env:     provider.EnvList(vars),
		Dir:     dir,
		Watch:   provider.Watch{Kind: provider.WatchProcess},
		Ready:   p.readyOf(b),
	}, nil
}

// ReadyDefault implements provider.ReadyDefaults: the entry's ready
// configuration, else the definition's.
func (p *Provider) ReadyDefault(_ context.Context, id string) (provider.ReadyConfig, error) {
	b, err := p.find(id)
	if err != nil {
		return provider.ReadyConfig{}, err
	}
	return p.readyOf(b), nil
}

func (p *Provider) readyOf(b built) provider.ReadyConfig {
	if b.entry != nil && b.entry.Ready != nil {
		return *b.entry.Ready
	}
	if p.def.Ready != nil {
		return *p.def.Ready
	}
	return provider.ReadyConfig{}
}

// Details returns what the definition says about a game.
// PartialMetadata implements provider.PartialMetadata: the details are what
// the user typed, the metadata enricher completes them.
func (p *Provider) PartialMetadata() bool { return true }

func (p *Provider) Details(ctx context.Context, id, lang string) (provider.Details, error) {
	b, err := p.find(id)
	if err != nil {
		return provider.Details{}, err
	}
	d := provider.Details{Source: "custom", Language: lang, FetchedAt: time.Now().UTC()}
	if e := b.entry; e != nil {
		d.Description = e.Description
		d.ShortDescription = firstLine(e.Description)
		d.Developers = e.Developers
		d.Publishers = e.Publishers
		d.ReleaseDate = e.ReleaseDate
	}
	if b.game.Platform != "" {
		d.Platforms = []string{b.game.Platform}
	}
	return d, nil
}

// expandShell replaces the placeholders with shell-quoted values.
func expandShell(tmpl string, env provider.SunshineEnv, values map[string]string) string {
	all := env.Placeholders()
	for k, v := range values {
		all[k] = v
	}
	return placeholderRE.ReplaceAllStringFunc(tmpl, func(m string) string {
		k := m[1 : len(m)-1]
		v, ok := all[k]
		if !ok {
			return m
		}
		return shellQuote(v)
	})
}

func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r == '/' || r == '.' || r == '-' || r == '_' || r == ':' || r == '=' || r == ',' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shellCommand(s string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/C", s}
	}
	return []string{"/bin/sh", "-c", s}
}

func executableExists(path string) bool {
	if filepath.IsAbs(path) {
		st, err := os.Stat(path)
		return err == nil && !st.IsDir()
	}
	_, err := exec.LookPath(path)
	return err == nil
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(line); len(r) > 300 {
		line = string(r[:300])
	}
	return line
}
