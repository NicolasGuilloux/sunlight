package steam

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/prompt"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/vdf"
)

// Ways to install a game into a chosen library (Config.LibraryInstall).
//
// Steam has no documented way to install into a given library: steam://install
// opens the client's install dialog, which waits for a click on the PC.
const (
	// LibraryInstallOff: steam://install only; Steam asks on the PC (its
	// dialog preselects the last library used). No library prompt, and
	// install_library is false.
	LibraryInstallOff = "off"
	// LibraryInstallManifest: write a stub appmanifest_<appid>.acf
	// (StateFlags 1026, update required) in the chosen library, then send
	// steam://install so the client downloads the game there, as an update
	// of a game it already knows, without its dialog. Experimental until
	// verified on a real client (see the README).
	LibraryInstallManifest = "manifest"
)

// ValidLibraryInstall checks a Config.LibraryInstall value ("" is off).
func ValidLibraryInstall(mode string) error {
	switch mode {
	case "", LibraryInstallOff, LibraryInstallManifest:
		return nil
	}
	return fmt.Errorf("steam library install %q: want off or manifest", mode)
}

// SetPrompter implements provider.PromptUser: the library prompt.
func (s *Provider) SetPrompter(p prompt.Prompter) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	s.prompter = p
}

func (s *Provider) getPrompter() prompt.Prompter {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	return s.prompter
}

// InstallLibraryEnabled reports whether installs can go into a chosen
// library (capability install_library).
func (s *Provider) InstallLibraryEnabled() bool {
	return s.cfg.LibraryInstall == LibraryInstallManifest
}

// InstallTo installs id into library (a path from Libraries), without
// asking. When a library prompt is open for the game, it is answered with
// library.
func (s *Provider) InstallTo(ctx context.Context, id, library string) (provider.Download, error) {
	if !s.InstallLibraryEnabled() {
		return provider.Download{}, fmt.Errorf("%w: Steam cannot install into a chosen library (see --steam-library-install)", provider.ErrNotSupported)
	}
	appid, err := parseAppID(id)
	if err != nil {
		return provider.Download{}, err
	}
	s.imu.Lock()
	defer s.imu.Unlock()
	s.ensureScanned()
	lib, err := s.library(ctx, library)
	if err != nil {
		return provider.Download{}, err
	}
	if t := s.ticket(appid); t != nil {
		if err := t.Answer(lib.Path, "install request"); err == nil {
			if d, ok := s.tracker.Pending(appid); ok {
				return d, nil
			}
		}
	}
	if a, ok := s.tracker.Apps()[appid]; ok {
		switch {
		case a.Download != nil:
			return *a.Download, nil
		case a.State == provider.StateInstalled:
			return provider.Download{}, provider.ErrAlreadyInstalled
		}
		// update_required: the game has a library already.
		return s.requestInstall(ctx, appid, a.Manifest.Name)
	}
	if d, ok := s.tracker.Pending(appid); ok && d.State != provider.StateUninstalling {
		return d, nil
	}
	return s.installTo(ctx, appid, s.nameOf(ctx, appid), lib, true)
}

// installChoice handles an install with no library given, for a game Steam
// does not know yet: one usable library installs there, several open the
// library prompt. handled is false when the plain steam://install applies.
func (s *Provider) installChoice(ctx context.Context, appid uint32, name string) (d provider.Download, handled bool, err error) {
	if !s.InstallLibraryEnabled() {
		return d, false, nil
	}
	all, _ := s.Libraries(ctx)
	var libs []provider.Library
	for _, l := range all {
		if l.Error == "" {
			libs = append(libs, l)
		}
	}
	if len(libs) == 0 {
		return d, false, nil
	}
	info, _ := s.appInfo(appid)
	need := info.InstallSize(runtime.GOOS)
	p := s.libraryPrompt(appid, name, libs, need)
	pr := s.getPrompter()
	if len(libs) == 1 || pr == nil {
		lib := libs[0]
		for i, o := range p.Options {
			if o.Recommended {
				lib = libs[i]
			}
		}
		d, err = s.installTo(ctx, appid, name, lib, true)
		return d, true, err
	}
	t, err := pr.Open(p)
	if err != nil {
		return d, true, err
	}
	s.pmu.Lock()
	if s.tickets == nil {
		s.tickets = map[uint32]*prompt.Ticket{}
	}
	s.tickets[appid] = t
	s.pmu.Unlock()
	d = s.tracker.RequestPrompt(appid, name, t.ID())
	s.log.Info("install requested: asking which library", "appid", appid, "name", name, "prompt", t.ID(), "libraries", len(libs), "size", need)
	s.cfg.Events.Publish(events.InstallRequested, d)
	go s.awaitLibrary(appid, name, t)
	return d, true, nil
}

// awaitLibrary waits for the library prompt of appid and installs there;
// a cancelled or expired prompt drops the install request.
func (s *Provider) awaitLibrary(appid uint32, name string, t *prompt.Ticket) {
	library, err := t.Wait(context.Background())
	s.pmu.Lock()
	if s.tickets[appid] == t {
		delete(s.tickets, appid)
	}
	s.pmu.Unlock()
	ref := events.GameRef{Provider: ProviderID, ID: strconv.FormatUint(uint64(appid), 10), Name: name}
	if err != nil {
		if _, ok := s.tracker.DropRequest(appid); ok {
			s.log.Info("install request dropped: library prompt closed", "appid", appid, "name", name, "reason", err.Error())
			s.cfg.Events.Publish(events.InstallCancelled, ref)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s.imu.Lock()
	defer s.imu.Unlock()
	if _, ok := s.tracker.Pending(appid); !ok {
		return // cancelled meanwhile
	}
	if _, known := s.tracker.Apps()[appid]; known {
		s.tracker.DropRequest(appid)
		return // Steam started it meanwhile (from the PC)
	}
	lib, err := s.library(ctx, library)
	if err == nil {
		_, err = s.installTo(ctx, appid, name, lib, false)
	}
	if err != nil {
		s.log.Warn("install into the chosen library failed", "appid", appid, "name", name, "library", library, "err", err.Error())
		if _, ok := s.tracker.DropRequest(appid); ok {
			s.cfg.Events.Publish(events.InstallCancelled, ref)
		}
	}
}

func (s *Provider) ticket(appid uint32) *prompt.Ticket {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	return s.tickets[appid]
}

// cancelPrompt closes the open library prompt of appid, if any.
func (s *Provider) cancelPrompt(appid uint32) {
	if t := s.ticket(appid); t != nil {
		t.Cancel("install cancelled")
	}
}

// installTo writes the stub manifest in lib and asks the client to pick it
// up. publish sends install.requested (already sent when a prompt asked).
func (s *Provider) installTo(ctx context.Context, appid uint32, name string, lib provider.Library, publish bool) (provider.Download, error) {
	info, _ := s.appInfo(appid)
	owner := ""
	if u, err := CurrentUser(s.cfg.Root, s.cfg.SteamID64); err == nil {
		owner = u.SteamID64
	}
	path, err := WriteStubManifest(lib.Path, appid, name, info.InstallDir, owner)
	if err != nil {
		return provider.Download{}, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return provider.Download{}, err
	}
	d := s.tracker.RequestStub(appid, name, path, fi.ModTime(), fi.Size())
	if err := s.cfg.Launcher.Open(ctx, InstallURI(appid)); err != nil {
		s.tracker.DropRequest(appid) // removes the stub
		if errors.Is(err, ErrNoLauncher) {
			return provider.Download{}, fmt.Errorf("%w: %v", provider.ErrUnavailable, err)
		}
		return provider.Download{}, err
	}
	s.log.Info("install requested into a library", "appid", appid, "name", name, "library", lib.Path, "manifest", path, "launcher", s.cfg.Launcher.Name())
	if publish {
		s.cfg.Events.Publish(events.InstallRequested, d)
	}
	return d, nil
}

// library returns the library whose path is path.
func (s *Provider) library(ctx context.Context, path string) (provider.Library, error) {
	libs, _ := s.Libraries(ctx)
	for _, l := range libs {
		if l.Path == path || normalizePath(l.Path) == normalizePath(path) {
			return l, nil
		}
	}
	return provider.Library{}, fmt.Errorf("%w: %s", provider.ErrUnknownLibrary, path)
}

// appInfo reads appid from the client's appinfo cache.
func (s *Provider) appInfo(appid uint32) (AppInfo, error) {
	infos, err := ReadAppInfo(filepath.Join(s.cfg.Root, "appcache", "appinfo.vdf"), map[uint32]bool{appid: true})
	if err != nil && len(infos) == 0 {
		return AppInfo{}, err
	}
	info, ok := infos[appid]
	if !ok {
		return AppInfo{}, fmt.Errorf("app %d not in appinfo.vdf", appid)
	}
	return info, nil
}

// libraryPrompt builds the "Where to install" prompt: one option per
// library (id = path), free space as detail, the default library
// recommended, libraries too small for need (when known) disabled.
func (s *Provider) libraryPrompt(appid uint32, name string, libs []provider.Library, need int64) prompt.Prompt {
	fr := strings.HasPrefix(strings.ToLower(s.cfg.Language), "fr")
	p := prompt.Prompt{Provider: ProviderID, GameID: strconv.FormatUint(uint64(appid), 10), GameName: name, Kind: prompt.KindChoice}
	if fr {
		p.Title = fmt.Sprintf("Où installer %s ?", name)
		if need > 0 {
			p.Message = fmt.Sprintf("Taille estimée : %s.", formatBytes(need, true))
		}
	} else {
		p.Title = fmt.Sprintf("Where to install %s?", name)
		if need > 0 {
			p.Message = fmt.Sprintf("Estimated size: %s.", formatBytes(need, false))
		}
	}
	steamLibs, _ := s.tracker.Libraries()
	labels := map[string]LibraryFolder{}
	for _, l := range steamLibs {
		labels[normalizePath(l.Path)] = l
	}
	def := -1
	if idx, ok := lastInstallFolder(s.cfg.Root, s.cfg.SteamID64); ok {
		for i, l := range libs {
			if f, ok := labels[normalizePath(l.Path)]; ok && f.Index == idx {
				def = i
			}
		}
	}
	for _, l := range libs {
		o := prompt.Option{ID: l.Path, Label: l.Path}
		if l.Label != "" {
			o.Label = fmt.Sprintf("%s (%s)", l.Label, l.Path)
		}
		if l.TotalBytes > 0 {
			if fr {
				o.Detail = formatBytes(l.FreeBytes, true) + " libres"
			} else {
				o.Detail = formatBytes(l.FreeBytes, false) + " free"
			}
		}
		if need > 0 && l.TotalBytes > 0 && need > l.FreeBytes {
			o.Disabled = true
			if fr {
				o.DisabledReason = fmt.Sprintf("Espace insuffisant : %s nécessaires", formatBytes(need, true))
			} else {
				o.DisabledReason = fmt.Sprintf("Not enough space: %s needed", formatBytes(need, false))
			}
		}
		p.Options = append(p.Options, o)
	}
	if def < 0 || p.Options[def].Disabled {
		// No usable default: the enabled library with the most free space.
		order := make([]int, len(libs))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool { return libs[order[a]].FreeBytes > libs[order[b]].FreeBytes })
		def = -1
		for _, i := range order {
			if !p.Options[i].Disabled {
				def = i
				break
			}
		}
	}
	if def >= 0 {
		p.Options[def].Recommended = true
	}
	return p
}

// lastInstallFolder reads LastInstallFolderIndex from the user's
// localconfig.vdf: the library the client's install dialog preselects.
func lastInstallFolder(root, steamID64 string) (int, bool) {
	u, err := CurrentUser(root, steamID64)
	if err != nil {
		return 0, false
	}
	data, err := os.ReadFile(filepath.Join(root, "userdata", u.AccountID(), "config", "localconfig.vdf"))
	if err != nil {
		return 0, false
	}
	kv, err := vdf.ParseBytes(data)
	if err != nil {
		return 0, false
	}
	v := kv.String("UserLocalConfigStore", "LastInstallFolderIndex")
	if v == "" {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	return n, err == nil
}

// formatBytes writes n as "412 GB" ("412 Go" in French), binary units as
// the Steam client shows them.
func formatBytes(n int64, fr bool) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	if fr {
		units = []string{"o", "Ko", "Mo", "Go", "To"}
	}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	var s string
	if f < 10 && i > 0 {
		s = strconv.FormatFloat(f, 'f', 1, 64)
		s = strings.TrimSuffix(s, ".0")
	} else {
		s = strconv.FormatFloat(f, 'f', 0, 64)
	}
	if fr {
		s = strings.ReplaceAll(s, ".", ",")
	}
	return s + " " + units[i]
}

// WriteStubManifest writes steamapps/appmanifest_<appid>.acf in library: an
// app the client must update (StateFlags 1026) with no files yet, so that
// it downloads it into that library. installdir defaults to the name
// without characters invalid in folder names. An existing manifest is never
// overwritten.
func WriteStubManifest(library string, appid uint32, name, installdir, owner string) (string, error) {
	if installdir == "" {
		installdir = safeDirName(name)
	}
	if installdir == "" || strings.ContainsAny(installdir, `/\`) || installdir == "." || installdir == ".." {
		return "", fmt.Errorf("steam: no install folder name for app %d", appid)
	}
	dir := filepath.Join(library, "steamapps")
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("steam: %s is not a Steam library (no steamapps)", library)
	}
	path := ManifestPath(library, appid)
	app := vdf.NewObject("AppState")
	for _, kv := range [][2]string{
		{"appid", strconv.FormatUint(uint64(appid), 10)},
		{"Universe", "1"},
		{"name", name},
		{"StateFlags", strconv.Itoa(int(FlagUpdateRequired | FlagUpdateStarted))}, // 1026
		{"installdir", installdir},
		{"LastUpdated", "0"},
		{"SizeOnDisk", "0"},
		{"buildid", "0"},
		{"LastOwner", owner},
		{"BytesToDownload", "0"},
		{"BytesDownloaded", "0"},
		{"AutoUpdateBehavior", "0"},
		{"AllowOtherDownloadsWhileRunning", "0"},
		{"ScheduledAutoUpdate", "0"},
	} {
		if kv[1] == "" && kv[0] == "LastOwner" {
			continue
		}
		app.Add(vdf.NewValue(kv[0], kv[1]))
	}
	root := vdf.NewObject("")
	root.Add(app)
	// O_EXCL: never replace a manifest Steam (or a user) wrote meanwhile.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%w: %s exists", provider.ErrBusy, path)
		}
		return "", err
	}
	if _, err := f.Write(vdf.Marshal(root)); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

func safeDirName(name string) string {
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return -1
		}
		return r
	}, name)
	return strings.TrimRight(strings.TrimSpace(name), ". ")
}
