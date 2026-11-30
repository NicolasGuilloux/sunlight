package provider

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/prompt"
)

// ArtworkSource adds artwork from a shared service (SteamGridDB) to games of
// any provider.
type ArtworkSource interface {
	// Cached returns known artwork without network access.
	Cached(g Game) (Artwork, bool)
	// Resolve fetches the artwork (and caches it).
	Resolve(ctx context.Context, g Game) (Artwork, error)
	// Prefetch resolves games in the background.
	Prefetch(games []Game)
}

// MetadataEnricher completes the games of providers whose metadata is
// partial (games added by hand, emulators): description, developers,
// release date, genres as categories, game modes as tags, fallback artwork.
type MetadataEnricher interface {
	// Cached returns what is known without network access; ok is false when
	// a lookup is still needed (the partial result is still usable).
	Cached(g Game, lang string) (e Enrichment, ok bool)
	// Resolve looks the game up (and caches the result).
	Resolve(ctx context.Context, g Game, lang string) (Enrichment, error)
	// Prefetch resolves games in the background, in lang.
	Prefetch(games []Game, lang string)
}

// Enrichment is what a MetadataEnricher adds to a game.
type Enrichment struct {
	Details    Details  `json:"details"`
	Categories []string `json:"categories,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Artwork    Artwork  `json:"artwork,omitzero"`
}

// Empty reports whether nothing was found.
func (e Enrichment) Empty() bool {
	return e.Details.Source == "" && len(e.Categories) == 0 && len(e.Tags) == 0 && e.Artwork.Empty()
}

// switchable is implemented by shared sources that can be turned off at
// runtime (no API key configured).
type switchable interface{ Enabled() bool }

// PartialMetadata is implemented by a MetadataSource whose details are only
// what the user typed (custom providers): the enricher completes them.
type PartialMetadata interface{ PartialMetadata() bool }

// Plain is implemented by providers whose entries must not be completed by
// the shared artwork and metadata sources (built-in shortcuts: a search for
// "Desktop" would only find unrelated games).
type Plain interface{ Plain() bool }

func isPlain(p Provider) bool {
	pl, ok := p.(Plain)
	return ok && pl.Plain()
}

// SessionView tells the registry which games are running.
type SessionView interface {
	Running(provider, id string) bool
}

// MarkView gives the marks a user set on a game through Sunlight; nil means
// never set, so the provider's own value stays.
type MarkView interface {
	Marks(provider, id string) (favorite, hidden *bool)
}

// Override is what the user chose for a game through Sunlight: the
// SteamGridDB and IGDB games to take artwork and metadata from, and images
// that replace the automatic ones. Zero fields keep the automatic value.
type Override struct {
	SteamGridDBID int     `json:"steamgriddb_id,omitempty"`
	IGDBID        uint64  `json:"igdb_id,omitempty"`
	Artwork       Artwork `json:"artwork,omitzero"`
}

// Empty reports whether nothing is overridden.
func (o Override) Empty() bool { return o == Override{} }

// OverrideView gives the user's choices for a game.
type OverrideView interface {
	Override(provider, id string) Override
}

// ReadyView gives the ready configuration the user chose for a game.
type ReadyView interface {
	Ready(provider, id string) *ReadyConfig
}

// ReadyDefaults is implemented by providers whose games come with their own
// ready configuration (provider definitions, shortcuts).
type ReadyDefaults interface {
	ReadyDefault(ctx context.Context, id string) (ReadyConfig, error)
}

// ActivityView gives the play history Sunlight recorded for a game.
type ActivityView interface {
	Activity(provider, id string) (Activity, bool)
}

// ArtworkPreference decides which artwork wins when both the provider and the
// shared source have one.
type ArtworkPreference string

const (
	PreferShared   ArtworkPreference = "steamgriddb" // shared source first, provider fills the gaps
	PreferProvider ArtworkPreference = "provider"    // provider first, shared source fills the gaps
)

// Registry holds the enabled providers and combines their games. Providers
// can be added and removed at runtime (custom providers).
type Registry struct {
	mu        sync.RWMutex
	providers []Provider
	byID      map[string]Provider
	runCtx    context.Context
	cancels   map[string]context.CancelFunc
	prompter  prompt.Prompter // given to providers that ask questions (SetPrompter)

	Artwork       ArtworkSource    // optional
	Metadata      MetadataEnricher // optional
	ArtworkPrefer ArtworkPreference
	Sessions      SessionView  // optional
	History       ActivityView // optional
	Marks         MarkView     // optional
	Overrides     OverrideView // optional
	// Readies gives the per-game ready configurations (optional); one wins
	// over the provider's.
	Readies ReadyView
	// PrepareReady, when set, completes the ready configuration of a plan
	// before it is sent (reference images of image probes).
	PrepareReady    func(*LaunchPlan)
	DefaultLanguage string // for Details, default "en"
	DetailsTimeout  time.Duration
	Log             *slog.Logger
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// NewRegistry checks provider ids are valid and unique.
func NewRegistry(ps ...Provider) (*Registry, error) {
	r := &Registry{byID: map[string]Provider{}, cancels: map[string]context.CancelFunc{},
		ArtworkPrefer: PreferShared, DefaultLanguage: "en", DetailsTimeout: 8 * time.Second, Log: slog.Default()}
	for _, p := range ps {
		if err := r.Add(p); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// ValidID reports whether id can be a provider id.
func ValidID(id string) bool { return validID.MatchString(id) }

// Add registers a provider. Its background job starts at once when the
// registry already runs.
func (r *Registry) Add(p Provider) error {
	if !validID.MatchString(p.ID()) {
		return fmt.Errorf("provider id %q: want lowercase letters, digits and dashes", p.ID())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byID[p.ID()]; dup {
		return fmt.Errorf("provider %q registered twice", p.ID())
	}
	r.byID[p.ID()] = p
	r.providers = append(r.providers, p)
	r.startLocked(p)
	return nil
}

// Replace registers p, replacing the provider with the same id if any.
func (r *Registry) Replace(p Provider) error {
	if !validID.MatchString(p.ID()) {
		return fmt.Errorf("provider id %q: want lowercase letters, digits and dashes", p.ID())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[p.ID()]; ok {
		r.removeLocked(p.ID())
	}
	r.byID[p.ID()] = p
	r.providers = append(r.providers, p)
	r.startLocked(p)
	return nil
}

// Remove unregisters a provider and stops its background job.
func (r *Registry) Remove(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[id]; !ok {
		return false
	}
	r.removeLocked(id)
	return true
}

func (r *Registry) removeLocked(id string) {
	delete(r.byID, id)
	for i, p := range r.providers {
		if p.ID() == id {
			r.providers = append(r.providers[:i:i], r.providers[i+1:]...)
			break
		}
	}
	if cancel, ok := r.cancels[id]; ok {
		cancel()
		delete(r.cancels, id)
	}
}

func (r *Registry) startLocked(p Provider) {
	r.givePrompterLocked(p)
	run, ok := p.(Runner)
	if !ok || r.runCtx == nil {
		return
	}
	ctx, cancel := context.WithCancel(r.runCtx)
	r.cancels[p.ID()] = cancel
	go run.Run(ctx)
}

// Providers returns the providers in registration order.
func (r *Registry) Providers() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Provider(nil), r.providers...)
}

// Get returns a provider by id.
func (r *Registry) Get(id string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byID[id]
	return p, ok
}

// IDs lists the provider ids.
func (r *Registry) IDs() []string {
	ps := r.Providers()
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.ID()
	}
	return out
}

// Info describes a provider for the API.
type Info struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Capabilities Capabilities `json:"capabilities"`
}

// Capabilities of provider p, including the shared artwork source.
func (r *Registry) Capabilities(p Provider) Capabilities {
	c := CapabilitiesOf(p)
	if isPlain(p) {
		return c
	}
	_, own := p.(interface{ HasArtwork() bool })
	c.Artwork = r.artwork() != nil || own
	if r.enrichable(p) {
		c.Metadata = true
	}
	return c
}

// artwork returns the shared artwork source, or nil when it is off.
func (r *Registry) artwork() ArtworkSource {
	if r.Artwork == nil {
		return nil
	}
	if s, ok := r.Artwork.(switchable); ok && !s.Enabled() {
		return nil
	}
	return r.Artwork
}

func (r *Registry) metadata() MetadataEnricher {
	if r.Metadata == nil {
		return nil
	}
	if s, ok := r.Metadata.(switchable); ok && !s.Enabled() {
		return nil
	}
	return r.Metadata
}

// enrichable reports whether the games of p get metadata from the enricher:
// providers without metadata, or with partial metadata.
func (r *Registry) enrichable(p Provider) bool {
	if r.metadata() == nil || isPlain(p) {
		return false
	}
	if _, ok := p.(MetadataSource); !ok {
		return true
	}
	pm, ok := p.(PartialMetadata)
	return ok && pm.PartialMetadata()
}

// Infos lists the providers with their capabilities.
func (r *Registry) Infos() []Info {
	ps := r.Providers()
	out := make([]Info, len(ps))
	for i, p := range ps {
		out[i] = Info{ID: p.ID(), Name: p.Name(), Capabilities: r.Capabilities(p)}
	}
	return out
}

// Games lists the games of every provider (or only f.Provider when set)
// that match f, sorted by name, with cached shared artwork and the running
// flag. Games whose shared artwork is unknown are queued for a background
// lookup.
func (r *Registry) Games(ctx context.Context, f Filter, opts ListOptions) ([]Game, error) {
	var out []Game
	var unknown []Game // to enrich
	fallback := map[[2]string]Artwork{}
	plainKeys := map[[2]string]bool{} // no shared artwork
	meta := r.metadata()
	for _, p := range r.Providers() {
		if f.Provider != "" && p.ID() != f.Provider {
			continue
		}
		gs, err := p.Games(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.ID(), err)
		}
		plain := isPlain(p)
		for i := range gs {
			setKind(&gs[i])
			r.applyOverrideIDs(&gs[i])
			if plain {
				plainKeys[[2]string{gs[i].Provider, gs[i].ID}] = true
			}
		}
		if r.enrichable(p) {
			// Labels first: the filter matches them.
			for i := range gs {
				e, ok := meta.Cached(gs[i], r.DefaultLanguage)
				if !ok {
					unknown = append(unknown, gs[i])
				}
				applyEnrichment(&gs[i], e)
				if !e.Artwork.Empty() {
					fallback[[2]string{gs[i].Provider, gs[i].ID}] = e.Artwork
				}
			}
		}
		out = append(out, gs...)
	}
	if len(unknown) > 0 {
		meta.Prefetch(unknown, r.DefaultLanguage)
	}
	var missing []Game
	kept := out[:0]
	for _, g := range out {
		r.decorate(&g)
		if !f.Match(g) {
			continue
		}
		if plainKeys[[2]string{g.Provider, g.ID}] {
			r.applyOverrideArtwork(&g) // only what the user chose
			kept = append(kept, g)
			continue
		}
		if !r.applyCachedArtwork(&g) {
			missing = append(missing, g)
		}
		if a, ok := fallback[[2]string{g.Provider, g.ID}]; ok {
			g.Artwork = g.Artwork.Merge(a)
		}
		r.applyOverrideArtwork(&g)
		kept = append(kept, g)
	}
	out = kept
	if a := r.artwork(); a != nil && len(missing) > 0 {
		a.Prefetch(missing)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].ID < out[j].ID
	})
	if out == nil {
		out = []Game{}
	}
	return out, nil
}

// GameOptions tunes Game.
type GameOptions struct {
	Details  bool   // fetch the metadata (MetadataSource)
	Language string // ISO 639-1, default DefaultLanguage
	// Automatic leaves out the images the user chose (Override.Artwork),
	// to show what the sources give.
	Automatic bool
}

// Game returns one game with resolved artwork and, when asked, its details.
// Artwork and details failures are logged, not returned: the game itself is
// still useful.
func (r *Registry) Game(ctx context.Context, providerID, id string, opts GameOptions) (Game, error) {
	p, ok := r.Get(providerID)
	if !ok {
		return Game{}, fmt.Errorf("%w: %q", ErrUnknownProvider, providerID)
	}
	g, err := p.Game(ctx, id)
	if err != nil {
		return Game{}, err
	}
	setKind(&g)
	r.applyOverrideIDs(&g)
	r.decorate(&g)
	lang := opts.Language
	if lang == "" {
		lang = r.DefaultLanguage
	}
	var extra *Enrichment
	if r.enrichable(p) {
		e, ok := r.metadata().Cached(g, lang)
		if !ok {
			mctx, cancel := context.WithTimeout(ctx, r.DetailsTimeout)
			res, err := r.metadata().Resolve(mctx, g, lang)
			cancel()
			if err != nil {
				r.Log.Warn("game metadata", "provider", providerID, "id", id, "err", err)
			} else {
				e = res
			}
		}
		applyEnrichment(&g, e)
		extra = &e
	}
	if a := r.artwork(); a != nil && !isPlain(p) {
		if !r.applyCachedArtwork(&g) {
			actx, cancel := context.WithTimeout(ctx, r.DetailsTimeout)
			a, err := a.Resolve(actx, g)
			cancel()
			if err != nil {
				r.Log.Warn("artwork", "provider", providerID, "id", id, "err", err)
			} else {
				g.Artwork = r.mergeArtwork(g.Artwork, a)
			}
		}
	}
	if extra != nil {
		g.Artwork = g.Artwork.Merge(extra.Artwork)
	}
	if !opts.Automatic {
		r.applyOverrideArtwork(&g)
	}
	if !opts.Details {
		return g, nil
	}
	var d Details
	have := false
	if ms, ok := p.(MetadataSource); ok {
		dctx, cancel := context.WithTimeout(ctx, r.DetailsTimeout)
		own, err := ms.Details(dctx, id, lang)
		cancel()
		if err != nil {
			r.Log.Warn("game details", "provider", providerID, "id", id, "err", err)
		} else {
			d, have = own, true
		}
	}
	if extra != nil && extra.Details.Source != "" {
		d, have = MergeDetails(d, extra.Details), true
	}
	if have {
		d.FillReleaseDate()
		g.Details = &d
	}
	return g, nil
}

// applyEnrichment adds the enricher's labels. Its artwork is merged last,
// after the shared artwork source, as the final fallback.
func applyEnrichment(g *Game, e Enrichment) {
	g.Categories = Labels(g.Categories, e.Categories)
	g.Tags = Labels(g.Tags, e.Tags)
}

// MergeDetails fills the empty fields of own with extra. Own values are
// what the user typed, so they win.
func MergeDetails(own, extra Details) Details {
	if extra.Source == "" {
		return own
	}
	if own.Source == "" {
		return extra
	}
	out := own
	str := func(a *string, b string) {
		if *a == "" {
			*a = b
		}
	}
	list := func(a *[]string, b []string) {
		if len(*a) == 0 {
			*a = b
		}
	}
	str(&out.ShortDescription, extra.ShortDescription)
	if out.Description == "" {
		out.Description, out.DescriptionHTML = extra.Description, extra.DescriptionHTML
	}
	list(&out.Developers, extra.Developers)
	list(&out.Publishers, extra.Publishers)
	list(&out.Genres, extra.Genres)
	list(&out.Features, extra.Features)
	list(&out.Platforms, extra.Platforms)
	if out.ReleaseDate == "" && out.ReleaseDateISO == "" {
		out.ReleaseDate, out.ReleaseDateISO, out.ReleaseYear = extra.ReleaseDate, extra.ReleaseDateISO, extra.ReleaseYear
	}
	str(&out.Website, extra.Website)
	str(&out.ControllerSupport, extra.ControllerSupport)
	str(&out.Languages, extra.Languages)
	str(&out.URL, extra.URL)
	if out.RequiredAge == 0 {
		out.RequiredAge = extra.RequiredAge
	}
	if out.Metacritic == nil {
		out.Metacritic = extra.Metacritic
	}
	if out.Rating == 0 {
		out.Rating = extra.Rating
	}
	if len(out.Screenshots) == 0 {
		out.Screenshots = extra.Screenshots
	}
	if len(out.Movies) == 0 {
		out.Movies = extra.Movies
	}
	out.ComingSoon = out.ComingSoon || extra.ComingSoon
	out.Source = own.Source + "+" + extra.Source
	return out
}

func (r *Registry) applyCachedArtwork(g *Game) bool {
	src := r.artwork()
	if src == nil {
		return true
	}
	a, ok := src.Cached(*g)
	if ok {
		g.Artwork = r.mergeArtwork(g.Artwork, a)
	}
	return ok
}

// mergeArtwork combines the provider's and the shared artwork. A local file
// from the provider always wins: it is an image the user picked (Steam ROM
// Manager, a custom game).
func (r *Registry) mergeArtwork(own, shared Artwork) Artwork {
	var out Artwork
	if r.ArtworkPrefer == PreferProvider {
		out = own.Merge(shared)
	} else {
		out = shared.Merge(own)
	}
	for _, k := range ArtworkKinds {
		if v := own.Get(k); IsLocalArtwork(v) {
			out.Set(k, v)
		}
	}
	return out
}

// IsLocalArtwork reports whether an artwork value is a file on this machine
// (served by the API) rather than a URL.
// Only absolute paths count (Unix, or Windows with a drive letter or UNC).
func IsLocalArtwork(v string) bool {
	if strings.HasPrefix(v, "/v1/") || strings.HasPrefix(v, "//") {
		return false
	}
	return strings.HasPrefix(v, "/") || strings.HasPrefix(v, `\\`) ||
		(len(v) > 2 && v[1] == ':' && (v[2] == '\\' || v[2] == '/') && ('a' <= v[0]|32 && v[0]|32 <= 'z'))
}

// applyOverrideIDs pins the SteamGridDB and IGDB games the user chose.
// It runs before artwork and metadata lookups, whose cache keys use them.
func (r *Registry) applyOverrideIDs(g *Game) {
	if r.Overrides == nil {
		return
	}
	o := r.Overrides.Override(g.Provider, g.ID)
	if o.SteamGridDBID != 0 {
		g.SteamGridDBID = o.SteamGridDBID
	}
	if o.IGDBID != 0 {
		g.IGDBID = o.IGDBID
	}
}

// applyOverrideArtwork puts the images the user chose over every other.
func (r *Registry) applyOverrideArtwork(g *Game) {
	if r.Overrides == nil {
		return
	}
	g.Artwork = r.Overrides.Override(g.Provider, g.ID).Artwork.Merge(g.Artwork)
}

// GameIDs returns a game as its provider gives it, with the SteamGridDB and
// IGDB games the user chose: what the artwork and metadata lookups use.
func (r *Registry) GameIDs(ctx context.Context, providerID, id string) (Game, error) {
	p, ok := r.Get(providerID)
	if !ok {
		return Game{}, fmt.Errorf("%w: %q", ErrUnknownProvider, providerID)
	}
	g, err := p.Game(ctx, id)
	if err != nil {
		return Game{}, err
	}
	r.applyOverrideIDs(&g)
	return g, nil
}

// Refresher is implemented by artwork and metadata sources that can look a
// game up again, ignoring their cache.
type Refresher interface {
	Refresh(ctx context.Context, g Game, lang string) error
}

// Refresh looks the artwork and metadata of a game up again.
func (r *Registry) Refresh(ctx context.Context, providerID, id string) error {
	g, err := r.GameIDs(ctx, providerID, id)
	if err != nil {
		return err
	}
	var errs []error
	if a := r.artwork(); a != nil {
		if _, err := a.Resolve(ctx, g); err != nil {
			errs = append(errs, err)
		}
	}
	p, _ := r.Get(providerID)
	if r.enrichable(p) {
		if rf, ok := r.metadata().(Refresher); ok {
			if err := rf.Refresh(ctx, g, r.DefaultLanguage); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// setKind fills a missing kind: providers only set it for shortcuts.
func setKind(g *Game) {
	if g.Kind == "" {
		g.Kind = KindGame
	}
}

// decorate adds what Sunlight knows about a game beyond its provider: the
// running flag, the user's marks and the play history (not for shortcuts). The history fills last_played when it
// is more recent, and playtime_minutes when the provider has none (Steam's
// own play time already counts the sessions started through Sunlight).
func (r *Registry) decorate(g *Game) {
	if g.PlatformName == "" {
		g.PlatformName = PlatformName(g.Platform)
	}
	if r.Sessions != nil && r.Sessions.Running(g.Provider, g.ID) {
		g.Running = true
	}
	if r.Marks != nil {
		fav, hidden := r.Marks.Marks(g.Provider, g.ID)
		if fav != nil {
			g.Favorite = *fav
		}
		if hidden != nil {
			g.Hidden = *hidden
		}
	}
	// Shortcuts stay out of play statistics (recently played, play time);
	// their sessions are still listed by /v1/activity.
	if r.History != nil && g.Kind != KindShortcut {
		if a, ok := r.History.Activity(g.Provider, g.ID); ok {
			g.Activity = &a
			if g.LastPlayed == nil || a.LastPlayed.After(*g.LastPlayed) {
				lp := a.LastPlayed
				g.LastPlayed = &lp
			}
			if g.PlaytimeMinutes == 0 {
				g.PlaytimeMinutes = a.TotalSeconds / 60
			}
		}
	}
}

// Launcher returns the launch capability of a provider.
func (r *Registry) Launcher(providerID string) (Launcher, error) {
	p, ok := r.Get(providerID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProvider, providerID)
	}
	l, ok := p.(Launcher)
	if !ok {
		return nil, fmt.Errorf("%w: %s cannot launch games", ErrNotSupported, p.Name())
	}
	return l, nil
}

// Installer returns the install capability of a provider.
func (r *Registry) Installer(providerID string) (Installer, error) {
	p, ok := r.Get(providerID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProvider, providerID)
	}
	in, ok := p.(Installer)
	if !ok {
		return nil, fmt.Errorf("%w: %s cannot install games", ErrNotSupported, p.Name())
	}
	return in, nil
}

// Canceller returns the cancel capability of a provider.
func (r *Registry) Canceller(providerID string) (Canceller, error) {
	return capability[Canceller](r, providerID, "cancel installs")
}

// Pauser returns the pause/resume capability of a provider.
func (r *Registry) Pauser(providerID string) (Pauser, error) {
	return capability[Pauser](r, providerID, "pause downloads")
}

// Updater returns the update capability of a provider.
func (r *Registry) Updater(providerID string) (Updater, error) {
	return capability[Updater](r, providerID, "start updates")
}

// LibraryInstaller returns the install-to-library capability of a provider.
func (r *Registry) LibraryInstaller(providerID string) (LibraryInstaller, error) {
	return capability[LibraryInstaller](r, providerID, "install into a chosen library")
}

// capability returns provider providerID as T, which must come with
// Installer (download control only makes sense for installers).
func capability[T any](r *Registry, providerID, what string) (T, error) {
	var zero T
	p, ok := r.Get(providerID)
	if !ok {
		return zero, fmt.Errorf("%w: %q", ErrUnknownProvider, providerID)
	}
	_, install := p.(Installer)
	c, ok := p.(T)
	if !ok || !install {
		return zero, fmt.Errorf("%w: %s cannot %s", ErrNotSupported, p.Name(), what)
	}
	return c, nil
}

// Plan builds the launch plan of a game, filling the identity fields.
func (r *Registry) Plan(ctx context.Context, providerID, id string, env SunshineEnv) (LaunchPlan, error) {
	l, err := r.Launcher(providerID)
	if err != nil {
		return LaunchPlan{}, err
	}
	plan, err := l.LaunchPlan(ctx, id, env)
	if err != nil {
		return LaunchPlan{}, err
	}
	plan.Provider, plan.GameID = providerID, id
	if plan.Watch.Kind == "" {
		plan.Watch.Kind = WatchProcess
	}
	if r.Readies != nil {
		if c := r.Readies.Ready(providerID, id); c != nil {
			plan.Ready = *c
		}
	}
	// The plan gets its own probes: preparing them (templates) must not
	// touch a provider definition or a stored override.
	plan.Ready.Probes = append([]ReadyProbe(nil), plan.Ready.Probes...)
	if r.PrepareReady != nil {
		r.PrepareReady(&plan)
	}
	return plan, nil
}

// ReadyConfig returns the ready configuration of a game: the provider's
// default, and the user's override (nil when none).
func (r *Registry) ReadyConfig(ctx context.Context, providerID, id string) (ReadyConfig, *ReadyConfig, error) {
	p, ok := r.Get(providerID)
	if !ok {
		return ReadyConfig{}, nil, fmt.Errorf("%w: %q", ErrUnknownProvider, providerID)
	}
	if _, err := p.Game(ctx, id); err != nil {
		return ReadyConfig{}, nil, err
	}
	var def ReadyConfig
	if rd, ok := p.(ReadyDefaults); ok {
		c, err := rd.ReadyDefault(ctx, id)
		if err != nil {
			return ReadyConfig{}, nil, err
		}
		def = c
	}
	var ov *ReadyConfig
	if r.Readies != nil {
		ov = r.Readies.Ready(providerID, id)
	}
	return def, ov, nil
}

// Downloads lists the active operations of every installer.
func (r *Registry) Downloads() []Download {
	out := []Download{}
	for _, p := range r.Providers() {
		if in, ok := p.(Installer); ok {
			out = append(out, in.Downloads()...)
		}
	}
	return out
}

// Libraries lists the install locations of every installer.
func (r *Registry) Libraries(ctx context.Context) []Library {
	out := []Library{}
	for _, p := range r.Providers() {
		in, ok := p.(Installer)
		if !ok {
			continue
		}
		libs, err := in.Libraries(ctx)
		if err != nil {
			r.Log.Warn("libraries", "provider", p.ID(), "err", err)
		}
		out = append(out, libs...)
	}
	return out
}

// Run starts the background jobs of the providers that have one, and of
// the providers added later.
func (r *Registry) Run(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runCtx = ctx
	for _, p := range r.providers {
		r.startLocked(p)
	}
}

// ErrUnknownProvider is returned for an unregistered provider id.
var ErrUnknownProvider = errors.New("unknown provider")
