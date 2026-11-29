package custom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Type is a known program a definition can target ("type": "lichii").
type Type struct {
	Name string `json:"name"`
	// Label is the program name shown in menus ("Lichii"); default Name.
	Label       string `json:"label,omitempty"`
	Description string `json:"description"`
	// Form adapts the settings form of the definitions of this type (help
	// texts, sections that do not apply). Optional.
	Form func(f *Form) `json:"-"`
	// Prepare fills the empty fields of def with the program's defaults
	// and returns the hooks of the provider.
	Prepare func(def *Definition, env Env) Hooks `json:"-"`
	// Detect returns a definition when the program is installed, used while
	// none of this type is saved.
	Detect func(env Env) (Definition, bool) `json:"-"`
}

// View is a definition as the API shows it.
type View struct {
	// Definition is what was saved (or detected): the user's settings.
	Definition Definition `json:"definition"`
	// Effective is the definition with the type defaults applied.
	Effective Definition `json:"effective"`
	// Saved is false for a definition not written to disk yet (detected, or
	// the empty manual provider).
	Saved    bool     `json:"saved"`
	Games    int      `json:"games"`
	Warnings []string `json:"warnings,omitempty"`
	// Error is set when a saved file cannot be used; the provider is then
	// not registered.
	Error string `json:"error,omitempty"`
	// Form is how the web UI edits the definition.
	Form Form `json:"form"`
	// EntryIDs are the ids of Definition.Games, in order (an entry without
	// an id gets one from its name).
	EntryIDs []string `json:"entry_ids,omitempty"`
}

type state struct {
	def   Definition
	saved bool
	err   string
	prov  *Provider
}

// Manager loads, saves and registers the custom providers.
type Manager struct {
	Dir      string // <data-dir>/providers
	Registry *provider.Registry
	Env      Env
	Types    map[string]Type
	// Reserved reports ids of built-in providers (steam).
	Reserved func(id string) bool
	// OnChange is called after a provider was added, changed or removed.
	OnChange func()

	mu   sync.Mutex
	defs map[string]*state
}

// ErrUnknown is returned for an unknown custom provider.
var ErrUnknown = errors.New("unknown custom provider")

// Load reads the saved definitions, registers them, then adds the manual
// provider and the detected programs that have no definition yet.
func (m *Manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Env.Log == nil {
		m.Env.Log = slog.Default()
	}
	m.defs = map[string]*state{}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return err
	}
	files, _ := filepath.Glob(filepath.Join(m.Dir, "*.json"))
	sort.Strings(files)
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		st := &state{saved: true}
		m.defs[id] = st
		b, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(b, &st.def)
		}
		if err == nil && st.def.ID != id {
			err = fmt.Errorf("id %q does not match the file name", st.def.ID)
		}
		if err == nil {
			st.prov, err = m.build(st.def)
		}
		if err == nil {
			err = m.Registry.Add(st.prov)
		}
		if err != nil {
			st.def.ID = id
			st.err = err.Error()
			st.prov = nil
			m.Env.Log.Error("custom provider not loaded", "file", f, "err", err)
		}
	}
	if _, ok := m.defs[ManualID]; !ok {
		m.addUnsaved(Definition{ID: ManualID, Name: "Custom games"})
	}
	for name, t := range m.Types {
		if t.Detect == nil || m.hasType(name) {
			continue
		}
		if def, ok := t.Detect(m.Env); ok {
			if _, taken := m.defs[def.ID]; !taken {
				m.addUnsaved(def)
				m.Env.Log.Info("provider detected", "provider", def.ID, "type", name)
			}
		}
	}
	return nil
}

func (m *Manager) hasType(name string) bool {
	for _, st := range m.defs {
		if st.def.Type == name {
			return true
		}
	}
	return false
}

func (m *Manager) addUnsaved(def Definition) {
	p, err := m.build(def)
	st := &state{def: def}
	if err == nil {
		err = m.Registry.Add(p)
	}
	if err != nil {
		st.err = err.Error()
	} else {
		st.prov = p
	}
	m.defs[def.ID] = st
}

// effective applies the type defaults to a copy of def.
func (m *Manager) effective(def Definition) (Definition, Hooks, error) {
	eff := cloneDef(def)
	var hooks Hooks
	if eff.Type != "" {
		t, ok := m.Types[eff.Type]
		if !ok {
			return eff, hooks, fmt.Errorf("unknown type %q (known: %s)", eff.Type, strings.Join(m.typeNames(), ", "))
		}
		hooks = t.Prepare(&eff, m.Env)
	}
	return eff, hooks, eff.Validate(m.Reserved)
}

func (m *Manager) build(def Definition) (*Provider, error) {
	eff, hooks, err := m.effective(def)
	if err != nil {
		return nil, err
	}
	return New(eff, m.Env, hooks), nil
}

func (m *Manager) typeNames() []string {
	var out []string
	for n := range m.Types {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// TypeList describes the known types.
func (m *Manager) TypeList() []Type {
	var out []Type
	for _, n := range m.typeNames() {
		out = append(out, m.Types[n])
	}
	return out
}

func (m *Manager) view(st *state) View {
	v := View{Definition: st.def, Saved: st.saved, Error: st.err, Form: m.Form(st.def)}
	for _, e := range st.def.Games {
		v.EntryIDs = append(v.EntryIDs, entryID(e))
	}
	if eff, _, err := m.effective(st.def); err == nil {
		v.Effective = eff
	} else {
		v.Effective = st.def
	}
	if st.prov != nil {
		games, _ := st.prov.Games(context.Background(), provider.ListOptions{})
		v.Games = len(games)
		v.Warnings = st.prov.Warnings()
	}
	return v
}

// List returns every custom provider, the manual one first.
func (m *Manager) List() []View {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.defs))
	for id := range m.defs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if (ids[i] == ManualID) != (ids[j] == ManualID) {
			return ids[i] == ManualID
		}
		return ids[i] < ids[j]
	})
	out := make([]View, 0, len(ids))
	for _, id := range ids {
		out = append(out, m.view(m.defs[id]))
	}
	return out
}

// Get returns one custom provider.
func (m *Manager) Get(id string) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.defs[id]
	if !ok {
		return View{}, fmt.Errorf("%w: %q", ErrUnknown, id)
	}
	return m.view(st), nil
}

// Is reports whether id is a custom provider.
func (m *Manager) Is(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.defs[id]
	return ok
}

// PreviewResult is what a definition would do.
type PreviewResult struct {
	Games    []provider.Game `json:"games"`
	Warnings []string        `json:"warnings,omitempty"`
	// Commands shows the expanded command of the first games, by id.
	Commands  map[string][]string `json:"commands,omitempty"`
	Effective Definition          `json:"effective"`
}

// Preview runs a definition without saving it.
func (m *Manager) Preview(ctx context.Context, def Definition) (PreviewResult, error) {
	normalize(&def)
	eff, hooks, err := m.effective(def)
	if err != nil {
		return PreviewResult{}, err
	}
	p := New(eff, m.Env, hooks)
	games, err := p.Games(ctx, provider.ListOptions{Refresh: true})
	if err != nil {
		return PreviewResult{}, err
	}
	res := PreviewResult{Games: games, Warnings: p.Warnings(), Commands: map[string][]string{}, Effective: eff}
	for i, g := range games {
		if i >= 3 {
			break
		}
		if plan, err := p.LaunchPlan(ctx, g.ID, provider.SunshineEnv{}); err == nil {
			res.Commands[g.ID] = plan.Command
		} else {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", g.Name, err))
		}
	}
	return res, nil
}

// Put validates, saves and (re)registers a definition.
func (m *Manager) Put(def Definition) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, err := m.putLocked(def)
	if err == nil && m.OnChange != nil {
		go m.OnChange()
	}
	return v, err
}

func (m *Manager) putLocked(def Definition) (View, error) {
	normalize(&def)
	if def.ID == ManualID && def.Name == "" {
		def.Name = "Custom games"
	}
	p, err := m.build(def)
	if err != nil {
		return View{}, err
	}
	b, err := json.MarshalIndent(def, "", "  ")
	if err != nil {
		return View{}, err
	}
	path := filepath.Join(m.Dir, def.ID+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return View{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return View{}, err
	}
	if err := m.Registry.Replace(p); err != nil {
		return View{}, err
	}
	st := &state{def: def, saved: true, prov: p}
	m.defs[def.ID] = st
	m.Env.Log.Info("custom provider saved", "provider", def.ID, "type", def.Type)
	return m.view(st), nil
}

// Delete removes a saved definition and its provider. The manual provider
// comes back empty; a detected program comes back at the next start (set
// "disabled" to turn it off instead).
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.defs[id]; !ok {
		return fmt.Errorf("%w: %q", ErrUnknown, id)
	}
	if err := os.Remove(filepath.Join(m.Dir, id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	m.Registry.Remove(id)
	delete(m.defs, id)
	if id == ManualID {
		m.addUnsaved(Definition{ID: ManualID, Name: "Custom games"})
	}
	m.Env.Log.Info("custom provider deleted", "provider", id)
	if m.OnChange != nil {
		go m.OnChange()
	}
	return nil
}

// PutGame adds or replaces a game entry of a custom provider. With an empty
// id, a new id is made from the name. It returns the entry as saved.
func (m *Manager) PutGame(providerID, id string, e Entry) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.defs[providerID]
	if !ok {
		return Entry{}, fmt.Errorf("%w: %q", ErrUnknown, providerID)
	}
	e.Name = strings.TrimSpace(e.Name)
	if e.Name == "" {
		return Entry{}, errors.New("name is required")
	}
	def := cloneDef(st.def)
	at := -1
	if id != "" {
		e.ID = id
		for i, g := range def.Games {
			if entryID(g) == id {
				at = i
			}
		}
	} else {
		taken := map[string]bool{}
		for _, g := range def.Games {
			taken[entryID(g)] = true
		}
		if st.prov != nil {
			games, _ := st.prov.Games(context.Background(), provider.ListOptions{})
			for _, g := range games {
				taken[g.ID] = true
			}
		}
		base := Slug(e.Name)
		e.ID = base
		for n := 2; taken[e.ID]; n++ {
			e.ID = fmt.Sprintf("%s-%d", base, n)
		}
	}
	if at >= 0 {
		def.Games[at] = e
	} else {
		def.Games = append(def.Games, e)
	}
	def.Hidden = remove(def.Hidden, e.ID)
	if _, err := m.putLocked(def); err != nil {
		return Entry{}, err
	}
	if m.OnChange != nil {
		go m.OnChange()
	}
	return e, nil
}

// DeleteGame removes a game: an entry is deleted, a scanned game is hidden.
func (m *Manager) DeleteGame(providerID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.defs[providerID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknown, providerID)
	}
	def := cloneDef(st.def)
	found := false
	kept := def.Games[:0]
	for _, g := range def.Games {
		if entryID(g) == id {
			found = true
			continue
		}
		kept = append(kept, g)
	}
	def.Games = kept
	scanned := false
	if st.prov != nil {
		if b, err := st.prov.find(id); err == nil && b.item != nil {
			scanned = true
		}
	}
	if scanned {
		def.Hidden = append(remove(def.Hidden, id), id)
	} else if !found {
		return fmt.Errorf("%w: %s/%s", provider.ErrNotFound, providerID, id)
	}
	if _, err := m.putLocked(def); err != nil {
		return err
	}
	if m.OnChange != nil {
		go m.OnChange()
	}
	return nil
}

func entryID(e Entry) string {
	if e.ID != "" {
		return e.ID
	}
	return Slug(e.Name)
}

func remove(list []string, v string) []string {
	out := list[:0:0]
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// normalize trims what users type around values.
func normalize(d *Definition) {
	d.ID = strings.TrimSpace(d.ID)
	d.Name = strings.TrimSpace(d.Name)
	d.Command = strings.TrimSpace(d.Command)
	d.Executable = strings.TrimSpace(d.Executable)
	for i := range d.Scan {
		d.Scan[i].Path = strings.TrimSpace(d.Scan[i].Path)
	}
	for i := range d.Games {
		d.Games[i].Name = strings.TrimSpace(d.Games[i].Name)
		d.Games[i].Command = strings.TrimSpace(d.Games[i].Command)
	}
}

// cloneDef deep-copies the slices and maps of a definition.
func cloneDef(d Definition) Definition {
	b, _ := json.Marshal(d)
	var out Definition
	_ = json.Unmarshal(b, &out)
	return out
}
