package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/NicolasGuilloux/sunlight/internal/custom"
	"github.com/NicolasGuilloux/sunlight/internal/prompt"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/session"
	"github.com/NicolasGuilloux/sunlight/internal/settings"
	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
)

// Sessions is what the tools need from the session manager.
type Sessions interface {
	Sessions() []session.Session
	PendingLaunch() (session.Pending, bool)
	RequestLaunch(ctx context.Context, providerID, id, client string) (session.Pending, error)
	StopGame(ctx context.Context, providerID, id string) (int, error)
}

// Backend gives the tools access to Sunlight.
type Backend struct {
	Registry    *provider.Registry
	Sessions    Sessions        // optional
	Custom      *custom.Manager // optional
	Logs        func() []string // optional
	Settings    func() any
	Services    *settings.Store // optional: API keys editable at run time
	Info        func() map[string]any
	SunshineApp string
	Prompts     *prompt.Manager // optional: questions asked by providers
	// Sunshine reports whether Sunshine works and restarts it (optional);
	// Language is the language of its texts (--language).
	Sunshine *sunshine.Health
	Language string
	// PublicGame rewrites local artwork paths into API URLs.
	PublicGame func(provider.Game) provider.Game
	// GetReady and SetReady read and change the ready detection of a game
	// (optional).
	GetReady func(ctx context.Context, providerID, id string) (any, error)
	SetReady func(ctx context.Context, providerID, id string, c *provider.ReadyConfig) (any, error)
}

type tool struct {
	name        string
	description string
	schema      map[string]any
	mutates     bool
	run         func(ctx context.Context, args json.RawMessage) (any, error)
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any  { return map[string]any{"type": "string", "description": desc} }
func boolean(d string) map[string]any { return map[string]any{"type": "boolean", "description": d} }
func integer(d string) map[string]any { return map[string]any{"type": "integer", "description": d} }

var definitionSchema = map[string]any{
	"type":        "object",
	"description": "A provider definition. Call provider_format for every field and examples.",
}

var entrySchema = map[string]any{
	"type": "object",
	"description": "A game entry: name (required), command, shell, path, working_dir, env, platform, categories, " +
		"tags, description, developers, publishers, release_date, steam_appid, igdb_id, steamgriddb_id, artwork {portrait, portrait_clean, hero, logo, header, icon} " +
		"(http(s) URLs or absolute file paths). See provider_format.",
}

func (s *Server) toolList() []tool {
	if s.tools != nil {
		return s.tools
	}
	s.tools = []tool{
		{name: "get_status", description: "Server overview: name, version, providers with their capabilities and status (executable found, scanned folders, warnings), libraries, running games.",
			schema: obj(map[string]any{}), run: s.getStatus},
		{name: "list_games", description: "List games of every provider, sorted by name. Filters combine.",
			schema: obj(map[string]any{
				"provider":  str("only this provider id"),
				"query":     str("name contains (case-insensitive)"),
				"category":  str("has this category"),
				"tag":       str("has this tag"),
				"installed": boolean("only installed (true) or not installed (false) games"),
				"limit":     integer("maximum number of games (default 200)"),
			}), run: s.listGames},
		{name: "get_game", description: "One game with its artwork, launch-relevant fields and metadata.",
			schema: obj(map[string]any{"provider": str("provider id"), "id": str("game id"), "details": boolean("include metadata (default true)")}, "provider", "id"),
			run:    s.getGame},
		{name: "launch_game", description: "Queue a game for launch. Games start through Sunshine: the user must then start a stream of the generic Sunshine app (named in the result) from Moonlight/Moonshine within 2 minutes; its command takes the queued game.",
			schema: obj(map[string]any{"provider": str("provider id"), "id": str("game id")}, "provider", "id"), mutates: true, run: s.launchGame},
		{name: "stop_game", description: "Stop a running game.",
			schema: obj(map[string]any{"provider": str("provider id"), "id": str("game id")}, "provider", "id"), mutates: true, run: s.stopGame},
		{name: "get_ready", description: "How Sunlight decides that a launched game is on screen (event game.ready): the provider's default, the user's override and the effective probes with the deadline.",
			schema: obj(map[string]any{"provider": str("provider id"), "id": str("game id")}, "provider", "id"), run: s.getReady},
		{name: "set_ready", description: "Set the ready detection of one game (any provider, Steam included), replacing the provider's; ready null goes back to the default. Format: see \"ready\" in provider_format. Image probes need a reference image saved from the web UI (Ready page of the game).",
			schema: obj(map[string]any{"provider": str("provider id"), "id": str("game id"),
				"ready": map[string]any{"type": []string{"object", "null"}, "description": "ready configuration: {match, timeout_seconds, debounce_ms, probes: [{type: fullscreen|window|image|log|command, ...}]}, or null"}},
				"provider", "id", "ready"), mutates: true, run: s.setReady},
		{name: "list_sessions", description: "Running and recent game sessions, and the queued launch.",
			schema: obj(map[string]any{}), run: s.listSessions},
		{name: "install_game", description: "Install a game (providers with the install capability, e.g. Steam).",
			schema: obj(map[string]any{"provider": str("provider id"), "id": str("game id")}, "provider", "id"), mutates: true, run: s.installGame},
		{name: "uninstall_game", description: "Uninstall a game (providers with the install capability).",
			schema: obj(map[string]any{"provider": str("provider id"), "id": str("game id")}, "provider", "id"), mutates: true, run: s.uninstallGame},
		{name: "cancel_install", description: "Cancel an install that is requested, queued, downloading or paused (providers with the cancel capability). A Steam download is cancelled by uninstalling the partial files.",
			schema: obj(map[string]any{"provider": str("provider id"), "id": str("game id")}, "provider", "id"), mutates: true, run: s.cancelInstall},
		{name: "list_providers", description: "Every provider with its capabilities, plus the custom provider definitions (saved settings, effective values with type defaults, game counts, warnings) and the known definition types.",
			schema: obj(map[string]any{}), run: s.listProviders},
		{name: "get_provider", description: "One custom provider: its definition, effective definition, warnings and games.",
			schema: obj(map[string]any{"id": str("provider id")}, "id"), run: s.getProvider},
		{name: "provider_format", description: "Documentation of the custom provider definition format, with examples. Read it before writing a definition.",
			schema: obj(map[string]any{}), run: s.providerFormat},
		{name: "preview_provider", description: "Dry run of a definition: validation errors, warnings (missing folders or executable), the games it would list and the command of the first ones. Nothing is saved.",
			schema: obj(map[string]any{"definition": definitionSchema}, "definition"), run: s.previewProvider},
		{name: "save_provider", description: "Create or replace a custom provider from a definition. It is validated, saved in the data directory and its games appear at once.",
			schema: obj(map[string]any{"definition": definitionSchema}, "definition"), mutates: true, run: s.saveProvider},
		{name: "delete_provider", description: "Delete a saved custom provider definition. A detected program (Lichii) comes back with its defaults at the next start; save it with \"disabled\": true to turn it off instead.",
			schema: obj(map[string]any{"id": str("provider id")}, "id"), mutates: true, run: s.deleteProvider},
		{name: "save_game", description: "Add or change a game entry in a custom provider (\"custom\" by default: the games added by hand). Without id, a new game is created with an id made from the name. With the id of a scanned game, the entry completes it (name, artwork, tags...).",
			schema:  obj(map[string]any{"provider": str("custom provider id (default \"custom\")"), "id": str("game id to replace (omit to create)"), "game": entrySchema}, "game"),
			mutates: true, run: s.saveGame},
		{name: "delete_game", description: "Remove a game from a custom provider: an entry is deleted, a scanned game is hidden.",
			schema: obj(map[string]any{"provider": str("custom provider id"), "id": str("game id")}, "provider", "id"), mutates: true, run: s.deleteGame},
		{name: "list_files", description: "List a folder on the gaming PC, to find emulators, ROM folders and images. Read-only.",
			schema: obj(map[string]any{"path": str("absolute folder path (default: the home folder)"), "pattern": str("glob on names, e.g. *.AppImage (case-insensitive)")}),
			run:    s.listFiles},
		{name: "read_logs", description: "The last lines of the Sunlight log.",
			schema: obj(map[string]any{"lines": integer("number of lines (default 100)")}), run: s.readLogs},
		{name: "get_settings", description: "The running configuration (secrets redacted), and which artwork and metadata services are configured.",
			schema: obj(map[string]any{}), run: s.getSettings},
		{name: "set_service_keys", description: "Set the API keys of the artwork and metadata services, checked against the service before they are saved. " +
			"SteamGridDB (artwork for every game; key from steamgriddb.com > Preferences > API) and IGDB (descriptions, developers, publishers, release dates, genres for any platform; " +
			"a Twitch application from dev.twitch.tv/console: client id and client secret). Omit a field to keep it, send \"\" to remove it. Only use keys the user gave you.",
			schema: obj(map[string]any{"steamgriddb_api_key": str("SteamGridDB API key"), "igdb_client_id": str("Twitch client id"),
				"igdb_client_secret": str("Twitch client secret")}), mutates: true, run: s.setServiceKeys},
		{name: "restart_sunshine", description: "Restart Sunshine (the streaming host) when it is stuck: get_status shows its state under sunshine " +
			"(ok, unhealthy, down, restarting) and whether it can restart now. Refused while a Moonlight client streams, a stream starts, " +
			"Sunshine runs an app or a game session runs; the restart ends no game then. Returns at once; Sunshine answers again a few seconds later.",
			schema: obj(map[string]any{}), mutates: true, run: s.restartSunshine},
		{name: "list_prompts", description: "Open questions asked by providers during an operation (for example which Steam library to install a game into), with their options. " +
			"An open prompt blocks its operation until it is answered, cancelled or expired.",
			schema: obj(map[string]any{}), run: s.listPrompts},
		{name: "answer_prompt", description: "Answer an open prompt with one of its option ids (not a disabled one), or cancel it with cancel: true, which aborts the operation that asked. " +
			"The first answer wins, from any client. Only answer what the user chose or clearly asked for.",
			schema:  obj(map[string]any{"id": str("prompt id"), "option": str("option id"), "cancel": boolean("cancel the prompt instead of answering")}, "id"),
			mutates: true, run: s.answerPrompt},
	}
	return s.tools
}

type gameRef struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

func compact(g provider.Game) map[string]any {
	m := map[string]any{"provider": g.Provider, "id": g.ID, "name": g.Name, "state": g.State, "installed": g.Installed}
	if g.Running {
		m["running"] = true
	}
	if g.Platform != "" {
		m["platform"] = g.Platform
	}
	if len(g.Categories) > 0 {
		m["categories"] = g.Categories
	}
	if len(g.Tags) > 0 {
		m["tags"] = g.Tags
	}
	if g.PlaytimeMinutes > 0 {
		m["playtime_minutes"] = g.PlaytimeMinutes
	}
	if g.Editable {
		m["editable"] = true
	}
	if g.InstallDir != "" {
		m["path"] = g.InstallDir
	}
	return m
}

func (s *Server) public(g provider.Game) provider.Game {
	if s.PublicGame != nil {
		return s.PublicGame(g)
	}
	return g
}

func (s *Server) getStatus(ctx context.Context, _ json.RawMessage) (any, error) {
	out := map[string]any{}
	if s.Info != nil {
		for k, v := range s.Info() {
			out[k] = v
		}
	}
	var ps []map[string]any
	for _, p := range s.Registry.Providers() {
		ps = append(ps, map[string]any{"id": p.ID(), "name": p.Name(), "capabilities": s.Registry.Capabilities(p), "status": p.Status(ctx)})
	}
	out["providers"] = ps
	out["libraries"] = s.Registry.Libraries(ctx)
	if s.Sessions != nil {
		out["sessions"] = session.LocalizedList(s.Sessions.Sessions(), s.Language)
	}
	if s.Sunshine != nil {
		out["sunshine"] = s.Sunshine.Refresh(ctx).Localized(s.Language)
	}
	return out, nil
}

func (s *Server) restartSunshine(ctx context.Context, _ json.RawMessage) (any, error) {
	if s.Sunshine == nil {
		return nil, errors.New("Sunshine was not found on this server")
	}
	if err := s.Sunshine.Restart(ctx); err != nil {
		var busy *sunshine.BusyError
		if errors.As(err, &busy) {
			return nil, fmt.Errorf("Sunshine cannot restart now: %s (%s)", busy.Text.String(s.Language), busy.Code)
		}
		return nil, err
	}
	return map[string]any{"state": sunshine.StateRestarting}, nil
}

func (s *Server) listGames(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Provider  string `json:"provider"`
		Query     string `json:"query"`
		Category  string `json:"category"`
		Tag       string `json:"tag"`
		Installed *bool  `json:"installed"`
		Limit     int    `json:"limit"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	f := provider.Filter{Provider: a.Provider, Installed: a.Installed, Query: a.Query}
	if a.Category != "" {
		f.Categories = []string{a.Category}
	}
	if a.Tag != "" {
		f.Tags = []string{a.Tag}
	}
	games, err := s.Registry.Games(ctx, f, provider.ListOptions{})
	if err != nil {
		return nil, err
	}
	if a.Limit <= 0 {
		a.Limit = 200
	}
	list := []map[string]any{}
	for i, g := range games {
		if i >= a.Limit {
			break
		}
		list = append(list, compact(g))
	}
	return map[string]any{"total": len(games), "games": list}, nil
}

func (s *Server) getGame(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		gameRef
		Details *bool `json:"details"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	g, err := s.Registry.Game(ctx, a.Provider, a.ID, provider.GameOptions{Details: a.Details == nil || *a.Details})
	if err != nil {
		return nil, err
	}
	return toMap(s.public(g)), nil
}

func (s *Server) launchGame(ctx context.Context, args json.RawMessage) (any, error) {
	var a gameRef
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if s.Sessions == nil {
		return nil, errNotAvailable
	}
	p, err := s.Sessions.RequestLaunch(ctx, a.Provider, a.ID, "AI assistant (MCP)")
	if err != nil {
		return nil, err
	}
	return map[string]any{"pending": p, "sunshine_app": s.SunshineApp,
		"next": fmt.Sprintf("Start a stream of the Sunshine app %q from Moonlight or Moonshine within 2 minutes.", s.SunshineApp)}, nil
}

func (s *Server) stopGame(ctx context.Context, args json.RawMessage) (any, error) {
	var a gameRef
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if s.Sessions == nil {
		return nil, errNotAvailable
	}
	n, err := s.Sessions.StopGame(ctx, a.Provider, a.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"stopped": n}, nil
}

func (s *Server) getReady(ctx context.Context, args json.RawMessage) (any, error) {
	var a gameRef
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if s.GetReady == nil {
		return nil, errNotAvailable
	}
	return s.GetReady(ctx, a.Provider, a.ID)
}

func (s *Server) setReady(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Provider string                `json:"provider"`
		ID       string                `json:"id"`
		Ready    *provider.ReadyConfig `json:"ready"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if s.SetReady == nil {
		return nil, errNotAvailable
	}
	return s.SetReady(ctx, a.Provider, a.ID, a.Ready)
}

func (s *Server) listSessions(ctx context.Context, _ json.RawMessage) (any, error) {
	out := map[string]any{"sessions": []session.Session{}}
	if s.Sessions != nil {
		out["sessions"] = session.LocalizedList(s.Sessions.Sessions(), s.Language)
		if p, ok := s.Sessions.PendingLaunch(); ok {
			out["pending"] = p
		}
	}
	return out, nil
}

func (s *Server) installGame(ctx context.Context, args json.RawMessage) (any, error) {
	var a gameRef
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	in, err := s.Registry.Installer(a.Provider)
	if err != nil {
		return nil, err
	}
	d, err := in.Install(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	return toMap(d), nil
}

func (s *Server) uninstallGame(ctx context.Context, args json.RawMessage) (any, error) {
	var a gameRef
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	in, err := s.Registry.Installer(a.Provider)
	if err != nil {
		return nil, err
	}
	if err := in.Uninstall(ctx, a.ID); err != nil {
		return nil, err
	}
	return map[string]any{"state": provider.StateUninstalling}, nil
}

func (s *Server) cancelInstall(ctx context.Context, args json.RawMessage) (any, error) {
	var a gameRef
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	c, err := s.Registry.Canceller(a.Provider)
	if err != nil {
		return nil, err
	}
	return c.Cancel(ctx, a.ID)
}

func (s *Server) customManager() (*custom.Manager, error) {
	if s.Custom == nil {
		return nil, errNotAvailable
	}
	return s.Custom, nil
}

func (s *Server) listProviders(ctx context.Context, _ json.RawMessage) (any, error) {
	out := map[string]any{"providers": s.Registry.Infos()}
	if s.Custom != nil {
		out["custom"] = s.Custom.List()
		out["types"] = s.Custom.TypeList()
	}
	return out, nil
}

func (s *Server) getProvider(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	m, err := s.customManager()
	if err != nil {
		return nil, err
	}
	v, err := m.Get(a.ID)
	if err != nil {
		return nil, err
	}
	out := toMap(v)
	games, _ := s.Registry.Games(ctx, provider.Filter{Provider: a.ID}, provider.ListOptions{})
	list := []map[string]any{}
	for i, g := range games {
		if i >= 300 {
			break
		}
		list = append(list, compact(g))
	}
	out["games"] = list
	out["game_count"] = len(games)
	return out, nil
}

func (s *Server) providerFormat(ctx context.Context, _ json.RawMessage) (any, error) {
	out := map[string]any{"format": formatDoc, "examples": examples}
	if s.Custom != nil {
		out["types"] = s.Custom.TypeList()
	}
	return out, nil
}

func decodeDefinition(args json.RawMessage) (custom.Definition, error) {
	var a struct {
		Definition json.RawMessage `json:"definition"`
	}
	if err := decode(args, &a); err != nil {
		return custom.Definition{}, err
	}
	var def custom.Definition
	if err := decode(a.Definition, &def); err != nil {
		return def, err
	}
	return def, nil
}

func (s *Server) previewProvider(ctx context.Context, args json.RawMessage) (any, error) {
	m, err := s.customManager()
	if err != nil {
		return nil, err
	}
	def, err := decodeDefinition(args)
	if err != nil {
		return nil, err
	}
	res, err := m.Preview(ctx, def)
	if err != nil {
		return nil, err
	}
	list := []map[string]any{}
	for i, g := range res.Games {
		if i >= 100 {
			break
		}
		list = append(list, compact(g))
	}
	return map[string]any{"valid": true, "total": len(res.Games), "games": list, "warnings": res.Warnings,
		"commands": res.Commands, "effective": res.Effective}, nil
}

func (s *Server) saveProvider(ctx context.Context, args json.RawMessage) (any, error) {
	m, err := s.customManager()
	if err != nil {
		return nil, err
	}
	def, err := decodeDefinition(args)
	if err != nil {
		return nil, err
	}
	v, err := m.Put(def)
	if err != nil {
		return nil, err
	}
	return toMap(v), nil
}

func (s *Server) deleteProvider(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	m, err := s.customManager()
	if err != nil {
		return nil, err
	}
	if err := m.Delete(a.ID); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": a.ID}, nil
}

func (s *Server) saveGame(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Provider string          `json:"provider"`
		ID       string          `json:"id"`
		Game     json.RawMessage `json:"game"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	var e custom.Entry
	if err := decode(a.Game, &e); err != nil {
		return nil, err
	}
	if a.Provider == "" {
		a.Provider = custom.ManualID
	}
	m, err := s.customManager()
	if err != nil {
		return nil, err
	}
	saved, err := m.PutGame(a.Provider, a.ID, e)
	if err != nil {
		return nil, err
	}
	return map[string]any{"provider": a.Provider, "id": saved.ID, "game": saved}, nil
}

func (s *Server) deleteGame(ctx context.Context, args json.RawMessage) (any, error) {
	var a gameRef
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	m, err := s.customManager()
	if err != nil {
		return nil, err
	}
	if err := m.DeleteGame(a.Provider, a.ID); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": a.Provider + "/" + a.ID}, nil
}

func (s *Server) listFiles(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Path == "" {
		a.Path, _ = os.UserHomeDir()
	}
	if !filepath.IsAbs(a.Path) {
		return nil, errors.New("path must be absolute")
	}
	ents, err := os.ReadDir(a.Path)
	if err != nil {
		return nil, err
	}
	type entry struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Size int64  `json:"size,omitempty"`
	}
	var list []entry
	for _, e := range ents {
		if a.Pattern != "" {
			if ok, _ := filepath.Match(strings.ToLower(a.Pattern), strings.ToLower(e.Name())); !ok {
				continue
			}
		}
		it := entry{Name: e.Name(), Type: "file"}
		switch {
		case e.Type()&os.ModeSymlink != 0:
			it.Type = "link"
			if st, err := os.Stat(filepath.Join(a.Path, e.Name())); err == nil && st.IsDir() {
				it.Type = "link-dir"
			}
		case e.IsDir():
			it.Type = "dir"
		default:
			if info, err := e.Info(); err == nil {
				it.Size = info.Size()
			}
		}
		list = append(list, it)
	}
	sort.SliceStable(list, func(i, j int) bool {
		di, dj := strings.HasSuffix(list[i].Type, "dir"), strings.HasSuffix(list[j].Type, "dir")
		if di != dj {
			return di
		}
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
	const max = 500
	out := map[string]any{"path": a.Path, "total": len(list)}
	if len(list) > max {
		list = list[:max]
		out["truncated"] = true
	}
	if list == nil {
		list = []entry{}
	}
	out["entries"] = list
	return out, nil
}

func (s *Server) readLogs(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Lines int `json:"lines"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if s.Logs == nil {
		return nil, errNotAvailable
	}
	lines := s.Logs()
	if a.Lines <= 0 {
		a.Lines = 100
	}
	if len(lines) > a.Lines {
		lines = lines[len(lines)-a.Lines:]
	}
	return map[string]any{"lines": lines}, nil
}

func (s *Server) getSettings(ctx context.Context, _ json.RawMessage) (any, error) {
	out := map[string]any{}
	if s.Settings != nil {
		out["settings"] = s.Settings()
	}
	if s.Services != nil {
		out["services"] = s.Services.Status()
	}
	return out, nil
}

func (s *Server) setServiceKeys(ctx context.Context, args json.RawMessage) (any, error) {
	if s.Services == nil {
		return nil, errors.New("the service keys cannot be changed on this server")
	}
	var p settings.Patch
	if err := decode(args, &p); err != nil {
		return nil, err
	}
	if err := s.Services.Apply(ctx, p); err != nil {
		return nil, err
	}
	return map[string]any{"services": s.Services.Status(), "note": "Artwork and metadata are fetched in the background; the library fills in over the next minutes."}, nil
}

// toMap turns a struct into the object MCP structured content wants.
func toMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}
