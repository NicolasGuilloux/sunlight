package steam

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The Steam client does not rewrite an app's manifest while it downloads
// (seen on steam-headless: StateFlags 1026 and BytesDownloaded 0 for the
// whole download, then the final manifest). Its content log tells more:
//
//	[2026-11-29 20:31:55] AppID 1030300 update started : download 0/2274106352, store 0/0, reuse 0/0, delta 0/0, stage 0/8225770198
//	[2026-11-29 20:31:55] AppID 1030300 App update changed : Running Update,Downloading,Staging,
//	[2026-11-29 20:32:39] Current download rate: 264.160 Mbps
//	[2026-11-29 20:33:10] AppID 1030300 App update changed : Running Update,Verifying Staged,
//	[2026-11-29 20:33:11] AppID 1030300 App update changed : Running Update,Committing,
//	[2026-11-29 20:33:12] AppID 1030300 finished update, 1 mounted depots (BuildID 22479045) : ...
//	[2026-11-29 20:31:33] AppID 1030300 update canceled : Priority (Suspended)
//	[2026-11-29 20:31:33] WARNING: BStartUpdateDepotsJob: 1030300 missing required app 1391110 - trying to install now but may be too late.
//
// It gives the totals, the phase and the global download rate, not the
// bytes done: those come from the staging folder (tracker.go).

// contentLogTail is how much of the end of content_log.txt is read.
const contentLogTail = 1 << 20

// Download phases from the content log.
const (
	phasePreallocating = "preallocating"
	phaseDownloading   = "downloading"
	phaseVerifying     = "verifying"
	phaseCommitting    = "committing"
)

// logApp is what the content log says about one app's current update.
type logApp struct {
	Started   time.Time // last "update started"
	Download  int64     // bytes to download
	Stage     int64     // bytes to stage (installed size of the update)
	Phase     string    // "" when no update runs
	Finished  bool      // "finished update" after the last start
	Suspended bool      // canceled or suspended by the scheduler
}

// active reports an update running now (with totals from its start).
func (a *logApp) active() bool {
	return a != nil && !a.Started.IsZero() && !a.Finished && !a.Suspended && a.Phase != ""
}

// contentLog is the parsed tail of content_log.txt.
type contentLog struct {
	Apps   map[uint32]*logApp
	Rate   float64   // bytes/s, last "Current download rate"
	RateAt time.Time // when it was logged
	// Deps maps a dependency app to the app that needs it ("missing
	// required app").
	Deps map[uint32]uint32
}

var (
	logLineRe     = regexp.MustCompile(`^\[(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)\] (.*)$`)
	logAppRe      = regexp.MustCompile(`^AppID (\d+) (.*)$`)
	logStartedRe  = regexp.MustCompile(`^update started : download (\d+)/(\d+), .*stage (\d+)/(\d+)`)
	logRateRe     = regexp.MustCompile(`^Current download rate: ([0-9.]+) Mbps`)
	logRequiredRe = regexp.MustCompile(`BStartUpdateDepotsJob: (\d+) missing required app (\d+)`)
)

// parseContentLog reads content log lines; timestamps are the client's
// local time.
func parseContentLog(r io.Reader, loc *time.Location) contentLog {
	cl := contentLog{Apps: map[uint32]*logApp{}, Deps: map[uint32]uint32{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		m := logLineRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		at, _ := time.ParseInLocation("2006-01-02 15:04:05", m[1], loc)
		msg := m[2]
		if r := logRateRe.FindStringSubmatch(msg); r != nil {
			mbps, _ := strconv.ParseFloat(r[1], 64)
			cl.Rate, cl.RateAt = mbps*1e6/8, at
			continue
		}
		if r := logRequiredRe.FindStringSubmatch(msg); r != nil {
			parent, _ := strconv.ParseUint(r[1], 10, 32)
			dep, _ := strconv.ParseUint(r[2], 10, 32)
			cl.Deps[uint32(dep)] = uint32(parent)
			continue
		}
		am := logAppRe.FindStringSubmatch(msg)
		if am == nil {
			continue
		}
		id64, err := strconv.ParseUint(am[1], 10, 32)
		if err != nil {
			continue
		}
		id, rest := uint32(id64), am[2]
		a := cl.Apps[id]
		if a == nil {
			a = &logApp{}
			cl.Apps[id] = a
		}
		switch {
		case strings.HasPrefix(rest, "update started"):
			if s := logStartedRe.FindStringSubmatch(rest); s != nil {
				a.Download, _ = strconv.ParseInt(s[2], 10, 64)
				a.Stage, _ = strconv.ParseInt(s[4], 10, 64)
			}
			a.Started, a.Phase, a.Finished, a.Suspended = at, phaseDownloading, false, false
		case strings.HasPrefix(rest, "App update changed"):
			a.Phase = updatePhase(rest)
		case strings.HasPrefix(rest, "update canceled"):
			a.Phase, a.Suspended = "", true
		case strings.HasPrefix(rest, "finished update"):
			a.Phase, a.Finished, a.Suspended = "", true, false
		case strings.HasPrefix(rest, "state changed"):
			if strings.Contains(rest, "(Suspended)") {
				a.Suspended = true
			} else if strings.Contains(rest, "Update Running") {
				a.Suspended = false
			}
		}
	}
	return cl
}

// updatePhase reads "App update changed : Running Update,Downloading,Staging,".
func updatePhase(line string) string {
	switch {
	case strings.Contains(line, "Committing"):
		return phaseCommitting
	case strings.Contains(line, "Verifying"):
		return phaseVerifying
	case strings.Contains(line, "Downloading"), strings.Contains(line, "Staging"):
		return phaseDownloading
	case strings.Contains(line, "Preallocating"):
		return phasePreallocating
	case strings.Contains(line, "Running Update"):
		return phaseDownloading // between two steps of a running update
	}
	return "" // None
}

// contentLogReader re-reads content_log.txt when it changes.
type contentLogReader struct {
	path string
	mod  time.Time
	size int64
	log  contentLog
}

// read returns the parsed tail of the log, cached while the file is
// unchanged; an empty log when it cannot be read.
func (r *contentLogReader) read() contentLog {
	fi, err := os.Stat(r.path)
	if err != nil {
		return contentLog{}
	}
	if fi.ModTime().Equal(r.mod) && fi.Size() == r.size && r.log.Apps != nil {
		return r.log
	}
	f, err := os.Open(r.path)
	if err != nil {
		return contentLog{}
	}
	defer f.Close()
	if fi.Size() > contentLogTail {
		f.Seek(-contentLogTail, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	if fi.Size() > contentLogTail {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:] // drop the partial first line
		}
	}
	r.log = parseContentLog(bytes.NewReader(b), time.Local)
	r.mod, r.size = fi.ModTime(), fi.Size()
	return r.log
}
