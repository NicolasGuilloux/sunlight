package sunshine

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"
)

// Devices keeps the clients paired with Sunshine, re-reading
// sunshine_state.json whenever it changes.
type Devices struct {
	path string
	log  *slog.Logger

	mu       sync.Mutex
	modTime  time.Time
	size     int64
	sum      [32]byte
	loaded   bool // the file was read and parsed at least once
	readable bool // the last read succeeded
	state    State
	byDER    map[string]Device // enabled devices by certificate DER
	onRemove []func(id string)
}

// OpenDevices loads the paired clients from path. A missing or unreadable
// file is not an error: there are no devices until it can be read.
func OpenDevices(path string, log *slog.Logger) *Devices {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	d := &Devices{path: path, log: log, byDER: map[string]Device{}}
	d.Refresh()
	return d
}

// Path is the sunshine_state.json being watched.
func (d *Devices) Path() string { return d.path }

// OnRemove registers f, called with the id of every device that is no longer
// paired (or was disabled) in Sunshine, after it stopped authenticating.
func (d *Devices) OnRemove(f func(id string)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onRemove = append(d.onRemove, f)
}

// Readable reports whether sunshine_state.json was read successfully.
func (d *Devices) Readable() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.readable
}

// UniqueID is Sunshine's host unique id ("" when unknown).
func (d *Devices) UniqueID() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state.UniqueID
}

// List returns the paired devices (enabled or not), sorted by name.
func (d *Devices) List() []Device {
	d.Refresh()
	d.mu.Lock()
	out := append([]Device(nil), d.state.Devices...)
	d.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Lookup returns the enabled device whose certificate is der. The file is
// checked first, so a device unpaired in Sunshine is refused at once.
func (d *Devices) Lookup(der []byte) (Device, bool) {
	if len(der) == 0 {
		return Device{}, false
	}
	d.Refresh()
	d.mu.Lock()
	defer d.mu.Unlock()
	dev, ok := d.byDER[string(der)]
	return dev, ok
}

// Refresh re-reads the file when its size or modification time changed.
func (d *Devices) Refresh() { d.refresh(false) }

func (d *Devices) refresh(force bool) {
	fi, statErr := os.Stat(d.path)
	d.mu.Lock()
	if statErr == nil && !force && d.loaded && fi.ModTime().Equal(d.modTime) && fi.Size() == d.size {
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()

	var st State
	var err error
	var sum [32]byte
	missing := false
	data, readErr := os.ReadFile(d.path)
	switch {
	case errors.Is(statErr, fs.ErrNotExist) || errors.Is(readErr, fs.ErrNotExist):
		// No file (Sunshine reset or never paired): nobody is paired.
		missing = true
	case readErr != nil:
		err = readErr
	default:
		sum = sha256.Sum256(data)
		st, err = ParseState(data)
	}

	d.mu.Lock()
	if err != nil {
		// Unreadable, or caught while Sunshine rewrites it (it writes in
		// place): keep the last list and try again on the next change.
		if d.readable || !d.loaded {
			d.log.Warn("sunshine state unreadable, keeping the last paired devices", "path", d.path, "err", err.Error())
		}
		d.readable, d.loaded = false, true
		d.modTime, d.size = time.Time{}, -1 // retry next time
		d.mu.Unlock()
		return
	}
	if d.loaded && d.readable && !missing && sum == d.sum {
		if statErr == nil {
			d.modTime, d.size = fi.ModTime(), fi.Size()
		}
		d.mu.Unlock()
		return
	}
	byDER := map[string]Device{}
	for _, dev := range st.Devices {
		if dev.Enabled {
			byDER[string(dev.DER)] = dev
		}
	}
	var removed []string
	newIDs := map[string]bool{}
	for _, dev := range byDER {
		newIDs[dev.ID()] = true
	}
	for _, dev := range d.byDER {
		if !newIDs[dev.ID()] {
			removed = append(removed, dev.ID())
		}
	}
	first := !d.loaded
	d.state, d.byDER, d.sum = st, byDER, sum
	d.loaded, d.readable = true, !missing
	if statErr == nil {
		d.modTime, d.size = fi.ModTime(), fi.Size()
	} else {
		d.modTime, d.size = time.Time{}, -1
	}
	listeners := append([]func(string){}, d.onRemove...)
	d.mu.Unlock()

	if !first {
		d.log.Info("sunshine paired devices reloaded", "path", d.path, "devices", len(byDER), "removed", len(removed))
	}
	sort.Strings(removed)
	for _, id := range removed {
		for _, f := range listeners {
			f(id)
		}
	}
}

// Run checks the file every interval (so a device unpaired in Sunshine loses
// its open event streams without waiting for a request), and re-reads it in
// full every 30 s in case a rewrite kept the same size and time.
func (d *Devices) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			force := now.Sub(last) >= 30*time.Second
			if force {
				last = now
			}
			d.refresh(force)
		}
	}
}
