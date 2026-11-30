package steam

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Tracker polls the library folders and appmanifest files, derives download
// state and progress, and publishes events. Steam rewrites a manifest while it
// downloads (BytesDownloaded / BytesToDownload, StateFlags), so polling every
// second while something is active is enough for a progress bar.
type Tracker struct {
	Root    string
	PathMap PathMapper
	Events  *events.Broker
	Log     *slog.Logger

	// ActiveInterval / IdleInterval are the polling periods while a download
	// is active and otherwise.
	ActiveInterval time.Duration
	IdleInterval   time.Duration
	// AttentionAfter is how long an install request may stay without a
	// manifest before we warn that the client may wait for a click.
	AttentionAfter time.Duration
	// RequestTTL drops unanswered requests.
	RequestTTL time.Duration
	// StallAfter is how long byte counters may stay still before a download
	// inferred from moving counters goes back to "queued".
	StallAfter time.Duration

	now func() time.Time

	mu       sync.RWMutex
	libs     []LibraryFolder
	libErr   error
	apps     map[uint32]*trackedApp
	requests map[uint32]*request
	files    map[string]fileStamp
	scanned  bool

	// The client's content log, for the progress of a running update and
	// the dependencies it installs (contentlog.go).
	clog contentLogReader
	cl   contentLog
	live map[uint32]*liveTrack
}

// liveTrack follows the progress of one running update from the content
// log and the staging folder.
type liveTrack struct {
	started time.Time // the update's "update started"
	// reliable: whether the staging folder's allocated size follows the
	// download (0 unknown yet, 1 yes, -1 no: the filesystem preallocates).
	reliable int
	estimate float64   // bytes downloaded, integrated from the log rate
	at       time.Time // last sample
}

type fileStamp struct {
	mod  time.Time
	size int64
	m    AppManifest
}

type trackedApp struct {
	m          AppManifest
	state      provider.State
	speed      float64   // smoothed bytes/s
	lastBytes  int64     // BytesDownloaded at lastChange
	lastChange time.Time // when the counters last moved
	updated    time.Time
}

type request struct {
	appid     uint32
	uninstall bool
	cancel    bool // uninstall sent to cancel an install (install.cancelled when done)
	name      string
	at        time.Time
	attention bool
	// promptID: the install waits for a prompt (which library); the
	// provider drops or continues the request when it is answered.
	promptID string
	// stub: the stub manifest Sunlight wrote for an install into a chosen
	// library, with its size and time; until the client rewrites it, the
	// install is still "requested". An unanswered stub is removed.
	stubPath string
	stubMod  time.Time
	stubSize int64
	// hold: the stub waits for a client restart (no expiry, hint shown);
	// restarted: a client restart already happened for it.
	hold      bool
	holdHint  i18n.Text
	restarted bool
	// remove: an uninstall (or the cancel of a download) done by removing
	// the app's manifest and files while the client restarts, instead of
	// steam://uninstall and its dialog; manifest is the app as it was.
	remove   bool
	manifest AppManifest
}

// stubPending reports whether req's stub manifest is still the one
// Sunlight wrote (the client has not taken it over).
func (req *request) stubPending() bool {
	if req == nil || req.stubPath == "" {
		return false
	}
	fi, err := os.Stat(req.stubPath)
	return err == nil && fi.ModTime().Equal(req.stubMod) && fi.Size() == req.stubSize
}

// removeStubLocked deletes req's stub manifest if the client has not taken
// it over, and forgets the app it made appear.
func (t *Tracker) removeStubLocked(req *request) {
	if t.removeStubFileLocked(req) {
		delete(t.apps, req.appid)
	}
}

// removeStubFileLocked deletes req's stub manifest if the client has not
// taken it over.
func (t *Tracker) removeStubFileLocked(req *request) bool {
	if !req.stubPending() {
		return false
	}
	if err := os.Remove(req.stubPath); err != nil {
		t.Log.Warn("steam: cannot remove stub manifest", "path", req.stubPath, "err", err)
		return false
	}
	delete(t.files, req.stubPath)
	return true
}

func (t *Tracker) defaults() {
	if t.ActiveInterval == 0 {
		t.ActiveInterval = time.Second
	}
	if t.IdleInterval == 0 {
		t.IdleInterval = 3 * time.Second
	}
	if t.AttentionAfter == 0 {
		t.AttentionAfter = 30 * time.Second
	}
	if t.RequestTTL == 0 {
		t.RequestTTL = 15 * time.Minute
	}
	if t.StallAfter == 0 {
		t.StallAfter = 20 * time.Second
	}
	if t.now == nil {
		t.now = time.Now
	}
	if t.Log == nil {
		t.Log = slog.Default()
	}
	if t.apps == nil {
		t.apps = map[uint32]*trackedApp{}
		t.requests = map[uint32]*request{}
		t.files = map[string]fileStamp{}
		t.live = map[uint32]*liveTrack{}
	}
	if t.clog.path == "" && t.Root != "" {
		t.clog.path = filepath.Join(t.Root, "logs", "content_log.txt")
	}
}

// Run polls until ctx is cancelled.
func (t *Tracker) Run(ctx context.Context) {
	t.mu.Lock()
	t.defaults()
	t.mu.Unlock()
	for {
		if err := t.Scan(); err != nil {
			t.Log.Warn("steam scan", "err", err)
		}
		interval := t.IdleInterval
		if t.busy() {
			interval = t.ActiveInterval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (t *Tracker) busy() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if len(t.requests) > 0 {
		return true
	}
	for _, a := range t.apps {
		if a.state.Active() {
			return true
		}
	}
	return false
}

// Scan performs one polling pass.
func (t *Tracker) Scan() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaults()
	now := t.now()

	libs, err := LibraryFolders(t.Root, t.PathMap)
	t.libs, t.libErr = libs, err

	seen := map[uint32]AppManifest{}
	seenPath := map[uint32]string{}
	files := map[string]fileStamp{}
	for _, lib := range libs {
		paths, err := ManifestPaths(lib.Path)
		if err != nil {
			continue // library on an unmounted disk, etc.
		}
		for _, p := range paths {
			fi, err := os.Stat(p)
			if err != nil {
				continue
			}
			st, ok := t.files[p]
			if !ok || !st.mod.Equal(fi.ModTime()) || st.size != fi.Size() {
				m, err := ReadAppManifest(p)
				if err != nil {
					// Steam may be rewriting the file; keep the previous version.
					if ok {
						files[p] = st
						seen[st.m.AppID] = st.m
						seenPath[st.m.AppID] = p
					}
					continue
				}
				st = fileStamp{mod: fi.ModTime(), size: fi.Size(), m: m}
			}
			files[p] = st
			if prev, dup := seen[st.m.AppID]; dup && prev.ModTime.After(st.m.ModTime) {
				continue // same app in two libraries: keep the newest manifest
			}
			seen[st.m.AppID] = st.m
			seenPath[st.m.AppID] = p
		}
	}
	t.files = files
	t.cl = t.clog.read()

	// The first scan only builds the initial picture: no events.
	pub := func(typ string, data any) {
		if t.scanned {
			t.Events.Publish(typ, data)
		}
	}
	changed := false
	for id, m := range seen {
		a, existed := t.apps[id]
		if !existed {
			a = &trackedApp{lastBytes: m.BytesDownloaded, lastChange: now}
			t.apps[id] = a
			changed = true
		}
		prevState := a.state
		prevBytes := a.lastBytes
		// The manifest is not rewritten during a download: the content log
		// and the staging folder give the progress.
		la := t.cl.Apps[id]
		liveActive := la.active() && m.State() != provider.StateInstalled
		if liveActive {
			var fresh bool
			if m, fresh = t.overlay(id, m, la, seenPath[id], now); fresh {
				// Measure the speed from the update's start, not from
				// when the app appeared (seen on Mewenn: a first ETA of
				// 53 minutes for a 16 s download).
				prevBytes, a.lastBytes, a.lastChange, a.speed = m.BytesDownloaded, m.BytesDownloaded, now, 0
			}
		} else {
			delete(t.live, id)
		}
		a.m = m
		a.updated = now

		// Speed from counter deltas.
		moved := false
		if m.BytesDownloaded != prevBytes {
			if existed && m.BytesDownloaded > prevBytes {
				dt := now.Sub(a.lastChange).Seconds()
				if dt > 0 {
					inst := float64(m.BytesDownloaded-prevBytes) / dt
					if a.speed == 0 {
						a.speed = inst
					} else {
						a.speed = 0.3*inst + 0.7*a.speed
					}
				}
				moved = true
			}
			a.lastBytes = m.BytesDownloaded
			a.lastChange = now
		}
		state := m.State()
		if (state == provider.StateQueued || state == provider.StateUpdateRequired) &&
			m.BytesToDownload > 0 && (moved || (a.speed > 0 && now.Sub(a.lastChange) < t.StallAfter)) {
			state = provider.StateDownloading
		}
		if liveActive && state != provider.StateUninstalling {
			state = provider.StateDownloading
		}
		if state != provider.StateDownloading || now.Sub(a.lastChange) >= t.StallAfter {
			a.speed = 0
		}
		a.state = state

		ref := t.ref(id, m.Name)
		req := t.requests[id]
		installReq := req != nil && !req.uninstall
		if installReq && req.stubPending() && seenPath[id] == req.stubPath {
			// Our stub, untouched: the client has not reacted yet.
			a.state = provider.StateRequested
			a.speed = 0
			continue
		}
		switch {
		case existed && prevState != state:
			pub(events.DownloadState, events.StateChange{GameRef: ref, From: string(prevState), To: string(state)})
		case !existed && state.Active():
			pub(events.DownloadState, events.StateChange{GameRef: ref, From: string(provider.StateNotInstalled), To: string(state)})
		}
		if moved {
			pub(events.DownloadProgress, t.download(a))
		}
		if state == provider.StateInstalled && ((existed && prevState != provider.StateInstalled) || (!existed && installReq)) {
			pub(events.InstallFinished, ref)
			changed = true
		}
		// The client reacted to an install request: from now on the manifest
		// drives the state.
		if installReq && state != provider.StateNotInstalled {
			t.Log.Info("steam picked up install", "appid", id, "name", m.Name, "state", state)
			if req.stubPath != "" && seenPath[id] != req.stubPath {
				// Installed elsewhere (from the client's dialog): our stub
				// is a leftover.
				t.removeStubFileLocked(req)
			}
			delete(t.requests, id)
		}
	}
	for id, a := range t.apps {
		if _, ok := seen[id]; ok {
			continue
		}
		delete(t.apps, id)
		changed = true
		ref := t.ref(id, a.m.Name)
		req := t.requests[id]
		switch {
		case req != nil && req.stubPath != "" && !req.uninstall && a.state == provider.StateRequested:
			// Our stub disappeared before the client took it over.
			pub(events.InstallCancelled, ref)
			delete(t.requests, id)
			continue
		case req != nil && req.cancel:
			pub(events.InstallCancelled, ref)
		default:
			pub(events.UninstallFinished, ref)
		}
		if req != nil && req.uninstall {
			delete(t.requests, id)
		}
	}

	// Requests still waiting for the client.
	for id, req := range t.requests {
		if req.promptID != "" || req.hold {
			continue // the prompt has its own expiry; the restart waits
		}
		age := now.Sub(req.at)
		ref := t.ref(id, req.name)
		switch {
		case age >= t.RequestTTL:
			delete(t.requests, id)
			t.removeStubLocked(req)
			if !req.uninstall {
				pub(events.InstallExpired, ref)
			}
		case age >= t.attentionAfter(req) && !req.attention:
			req.attention = true
			if a := t.apps[id]; a != nil {
				pub(events.InstallAttention, t.download(a))
			} else {
				pub(events.InstallAttention, t.requestDownload(req))
			}
		}
	}

	if changed {
		pub(events.LibraryChanged, nil)
	}
	t.scanned = true
	return err
}

// stubAttentionAfter: after its restart, the client takes a stub over
// only once it has started (40 s on steam-headless, 2026-11-29).
const stubAttentionAfter = 2 * time.Minute

// attentionAfter is how long req may wait before install.attention.
func (t *Tracker) attentionAfter(req *request) time.Duration {
	if req.stubPath != "" {
		return max(t.AttentionAfter, stubAttentionAfter)
	}
	return t.AttentionAfter
}

func (t *Tracker) requestDownload(req *request) provider.Download {
	d := provider.Download{
		Provider:    ProviderID,
		ID:          strconv.FormatUint(uint64(req.appid), 10),
		Name:        req.name,
		State:       provider.StateRequested,
		RequestedAt: req.at,
		UpdatedAt:   req.at,
	}
	if req.uninstall {
		d.State = provider.StateUninstalling
	}
	d.SetHint(req.hint())
	d.PromptID = req.promptID
	t.markDependency(&d, req.appid)
	return d
}

// hint explains a request that waits: for a restart, or with no reaction
// from the client.
func (req *request) hint() i18n.Text {
	switch {
	case req.hold:
		return req.holdHint
	case req.attention && req.stubPath != "":
		return i18n.New(i18n.SteamStubAttention)
	case req.attention:
		return i18n.New(i18n.SteamAttentionDialog)
	}
	return i18n.Text{}
}

func (t *Tracker) download(a *trackedApp) provider.Download {
	p := a.m.Progress()
	p.SpeedBps = a.speed
	if a.speed > 0 && p.BytesTotal > p.BytesDownloaded {
		p.ETASeconds = int64(float64(p.BytesTotal-p.BytesDownloaded) / a.speed)
	}
	d := provider.Download{
		Provider:  ProviderID,
		ID:        strconv.FormatUint(uint64(a.m.AppID), 10),
		Name:      a.m.Name,
		State:     a.state,
		Progress:  p,
		UpdatedAt: a.updated,
	}
	if req := t.requests[a.m.AppID]; req != nil {
		d.RequestedAt = req.at
		d.SetHint(req.hint())
		if req.uninstall && d.State != provider.StateUninstalling {
			d.State = provider.StateUninstalling
		}
	}
	t.markDependency(&d, a.m.AppID)
	if d.Hint == "" && !d.Dependency && d.State == provider.StateQueued {
		d.SetHint(t.dependencyHint(a.m.AppID))
	}
	return d
}

// Request records that an install or uninstall was sent to the client.
func (t *Tracker) Request(appid uint32, name string, uninstall bool) provider.Download {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaults()
	req := &request{appid: appid, name: name, uninstall: uninstall, at: t.now()}
	t.requests[appid] = req
	if a := t.apps[appid]; a != nil && !uninstall {
		return t.download(a)
	}
	return t.requestDownload(req)
}

// RequestPrompt records an install waiting for prompt promptID (state
// install_requested with prompt_id).
func (t *Tracker) RequestPrompt(appid uint32, name, promptID string) provider.Download {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaults()
	req := &request{appid: appid, name: name, at: t.now(), promptID: promptID}
	t.requests[appid] = req
	return t.requestDownload(req)
}

// RequestStub records an install into a library through the stub manifest
// at path (its size and modification time as written).
func (t *Tracker) RequestStub(appid uint32, name, path string, mod time.Time, size int64) provider.Download {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaults()
	req := &request{appid: appid, name: name, at: t.now(), stubPath: path, stubMod: mod, stubSize: size}
	t.requests[appid] = req
	return t.requestDownload(req)
}

// HoldRestart marks the requests that still need a client restart as
// waiting for it (no expiry meanwhile, hint shown) and returns their app
// ids: stub installs not taken over and removals, each without a restart
// for them yet. reason says why the restart waits ("" when it happens now:
// restarting records it, they will not need another).
func (t *Tracker) HoldRestart(reason i18n.Text, restarting bool) (installs, removals []uint32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaults()
	for id, req := range t.requests {
		switch {
		case req.restarted:
			continue
		case req.remove:
			req.holdHint = i18n.New(i18n.SteamRemoving)
			if !restarting {
				req.holdHint = i18n.New(i18n.SteamRemoveWaiting, reason)
			}
			removals = append(removals, id)
		case !req.uninstall && req.stubPath != "" && req.stubPending():
			req.holdHint = i18n.New(i18n.SteamRestarting)
			if !restarting {
				req.holdHint = i18n.New(i18n.SteamRestartWaiting, reason)
			}
			installs = append(installs, id)
		default:
			continue
		}
		req.hold, req.restarted = true, restarting
	}
	sort.Slice(installs, func(i, j int) bool { return installs[i] < installs[j] })
	sort.Slice(removals, func(i, j int) bool { return removals[i] < removals[j] })
	return installs, removals
}

// ReleaseHolds ends the wait of HoldRestart: expiry and attention count
// from now.
func (t *Tracker) ReleaseHolds() {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for _, req := range t.requests {
		if req.hold {
			req.hold, req.holdHint, req.at, req.attention = false, i18n.Text{}, now, false
		}
	}
}

// RequestRemoval records an uninstall (cancel: of a download) done by
// removing m's manifest and files during a client restart.
func (t *Tracker) RequestRemoval(m AppManifest, cancel bool) provider.Download {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaults()
	req := &request{appid: m.AppID, name: m.Name, uninstall: true, cancel: cancel, at: t.now(), remove: true, manifest: m}
	t.requests[m.AppID] = req
	if a := t.apps[m.AppID]; a != nil {
		return t.download(a)
	}
	return t.requestDownload(req)
}

// removal returns the manifest of a pending removal of appid, and whether
// another app of the same library uses the same install folder (then it
// is kept).
func (t *Tracker) removal(appid uint32) (m AppManifest, shared, ok bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	req := t.requests[appid]
	if req == nil || !req.remove {
		return AppManifest{}, false, false
	}
	m = req.manifest
	for id, a := range t.apps {
		if id != appid && a.m.Library == m.Library && strings.EqualFold(a.m.InstallDir, m.InstallDir) {
			shared = true
		}
	}
	return m, shared, true
}

// removing reports whether a removal of appid waits for its restart.
func (t *Tracker) removing(appid uint32) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	req := t.requests[appid]
	return req != nil && req.remove
}

// dropRemoval forgets a removal that could not be done: the game stays.
func (t *Tracker) dropRemoval(appid uint32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if req := t.requests[appid]; req != nil && req.remove {
		delete(t.requests, appid)
	}
}

// RequestCancel records that an uninstall was sent to cancel the install of
// appid: when its manifest disappears, InstallCancelled is published instead
// of UninstallFinished.
func (t *Tracker) RequestCancel(appid uint32, name string) provider.Download {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaults()
	req := &request{appid: appid, name: name, uninstall: true, cancel: true, at: t.now()}
	t.requests[appid] = req
	if a := t.apps[appid]; a != nil {
		return t.download(a)
	}
	return t.requestDownload(req)
}

// DropRequest forgets an install request the client has not picked up yet
// (no manifest). It reports whether there was one.
func (t *Tracker) DropRequest(appid uint32) (provider.Download, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaults()
	req := t.requests[appid]
	if req == nil || req.uninstall {
		return provider.Download{}, false
	}
	t.removeStubLocked(req) // the app disappears with our stub
	if _, ok := t.apps[appid]; ok {
		return provider.Download{}, false
	}
	delete(t.requests, appid)
	d := t.requestDownload(req)
	d.State, d.UpdatedAt = provider.StateNotInstalled, t.now()
	d.SetHint(i18n.Text{})
	return d, true
}

// cancelling reports whether a cancel uninstall is pending for appid.
func (t *Tracker) cancelling(appid uint32) (provider.Download, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	req := t.requests[appid]
	if req == nil || !req.cancel {
		return provider.Download{}, false
	}
	if a := t.apps[appid]; a != nil {
		return t.download(a), true
	}
	return t.requestDownload(req), true
}

// Pending returns the open request for appid, if any.
func (t *Tracker) Pending(appid uint32) (provider.Download, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	req := t.requests[appid]
	if req == nil {
		return provider.Download{}, false
	}
	if a := t.apps[appid]; a != nil {
		return t.download(a), true
	}
	return t.requestDownload(req), true
}

// Downloads lists active operations, newest request first then by name.
func (t *Tracker) Downloads() []provider.Download {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var out []provider.Download
	for id, a := range t.apps {
		req := t.requests[id]
		if a.state.Active() || (req != nil && req.uninstall) {
			out = append(out, t.download(a))
		}
	}
	for id, req := range t.requests {
		if _, ok := t.apps[id]; !ok {
			out = append(out, t.requestDownload(req))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].RequestedAt.Equal(out[j].RequestedAt) {
			return out[i].RequestedAt.After(out[j].RequestedAt)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// AppSnapshot is the tracker's view of one installed (or installing) app.
type AppSnapshot struct {
	Manifest AppManifest
	State    provider.State
	Download *provider.Download // set when active
}

// Apps returns the apps that have a manifest.
func (t *Tracker) Apps() map[uint32]AppSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[uint32]AppSnapshot, len(t.apps))
	for id, a := range t.apps {
		s := AppSnapshot{Manifest: a.m, State: a.state}
		if a.state.Active() {
			d := t.download(a)
			s.Download = &d
		}
		out[id] = s
	}
	return out
}

// Manifests returns the current manifests (for the local owned source).
func (t *Tracker) Manifests() []AppManifest {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]AppManifest, 0, len(t.apps))
	for _, a := range t.apps {
		out = append(out, a.m)
	}
	return out
}

// Libraries returns the library folders seen by the last scan.
func (t *Tracker) Libraries() ([]LibraryFolder, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return append([]LibraryFolder(nil), t.libs...), t.libErr
}

// Scanned reports whether at least one scan completed.
func (t *Tracker) Scanned() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.scanned
}
