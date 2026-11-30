package steam

import (
	"path/filepath"
	"strconv"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// overlay fills m's download counters for a running update (la, from the
// content log): the totals from "update started"; the bytes staged from
// the allocated size of steamapps/downloading/<appid> when the filesystem
// allocates as data arrives (ZFS on steam-headless: Steam preallocates the
// files, so the apparent size is the full size from the start), scaled to
// the download; else the log's download rate integrated over time (at most
// 99 %). Verifying and committing count as fully downloaded. Called with
// t.mu held.
// fresh is true on the first sample of an update: the speed starts from
// there.
func (t *Tracker) overlay(id uint32, m AppManifest, la *logApp, manifestPath string, now time.Time) (_ AppManifest, fresh bool) {
	lt := t.live[id]
	if lt == nil || !lt.started.Equal(la.Started) {
		lt = &liveTrack{started: la.Started, at: now}
		t.live[id] = lt
		fresh = true
	}
	m.BytesToDownload, m.BytesToStage = la.Download, la.Stage
	var done, staged int64
	switch la.Phase {
	case phaseVerifying, phaseCommitting:
		done, staged = la.Download, la.Stage
	default:
		dir := filepath.Join(filepath.Dir(manifestPath), "downloading", strconv.FormatUint(uint64(id), 10))
		apparent, allocated, ok := dirAllocation(dir)
		if lt.reliable == 0 && ok && apparent > 0 && la.Phase == phaseDownloading {
			// Decided once per update, on the first sample: preallocated
			// files already use all their space.
			lt.reliable = -1
			if float64(allocated) < 0.9*float64(apparent) {
				lt.reliable = 1
			}
		}
		if lt.reliable == 1 && la.Stage > 0 {
			staged = min(allocated, la.Stage)
			done = int64(float64(staged) / float64(la.Stage) * float64(la.Download))
		} else {
			if !t.cl.RateAt.Before(la.Started) && la.Phase == phaseDownloading {
				lt.estimate += t.cl.Rate * now.Sub(lt.at).Seconds()
			}
			done = int64(min(lt.estimate, 0.99*float64(la.Download)))
		}
	}
	lt.at = now
	m.BytesDownloaded = max(m.BytesDownloaded, min(done, la.Download))
	m.BytesStaged = max(m.BytesStaged, min(staged, la.Stage))
	return m, fresh
}

// dependencyOf says whether app id is a dependency (a Steam runtime or
// redistributable) and of which game: the app the content log says needs
// it, else the only game being installed. Called with t.mu held.
func (t *Tracker) dependencyOf(id uint32, name string) (bool, uint32) {
	if !looksLikeTool(id, name) {
		return false, 0
	}
	if p, ok := t.cl.Deps[id]; ok {
		return true, p
	}
	games := map[uint32]bool{}
	for oid, a := range t.apps {
		if oid != id && a.state.Active() && !looksLikeTool(oid, a.m.Name) {
			games[oid] = true
		}
	}
	for oid, r := range t.requests {
		if oid != id && !r.uninstall && !looksLikeTool(oid, r.name) {
			games[oid] = true
		}
	}
	if len(games) == 1 {
		for g := range games {
			return true, g
		}
	}
	return true, 0
}

// markDependency sets the dependency fields of d.
func (t *Tracker) markDependency(d *provider.Download, id uint32) {
	dep, parent := t.dependencyOf(id, d.Name)
	d.Dependency = dep
	if parent != 0 {
		d.DependencyOf = strconv.FormatUint(uint64(parent), 10)
	}
}

// ref is the event payload naming app id.
func (t *Tracker) ref(id uint32, name string) events.GameRef {
	r := events.GameRef{Provider: ProviderID, ID: strconv.FormatUint(uint64(id), 10), Name: name}
	dep, parent := t.dependencyOf(id, name)
	r.Dependency = dep
	if parent != 0 {
		r.DependencyOf = strconv.FormatUint(uint64(parent), 10)
	}
	return r
}

// dependencyHint explains a queued game waiting for a dependency being
// installed for it ("" otherwise).
func (t *Tracker) dependencyHint(id uint32) i18n.Text {
	for oid, a := range t.apps {
		if oid == id || a.state != provider.StateDownloading {
			continue
		}
		if dep, parent := t.dependencyOf(oid, a.m.Name); dep && parent == id {
			return i18n.New(i18n.SteamDependencyFirst, a.m.Name)
		}
	}
	return i18n.Text{}
}
