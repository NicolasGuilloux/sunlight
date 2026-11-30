package sunshine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
)

// Sunshine can get stuck while still answering: on Mewenn (2026-11-30,
// Sunshine 2026.906) every launch-type request failed with "Property tree
// is empty. Probably, control flow got interrupted by an unexpected C++
// exception. This is a bug in Sunshine. Moonlight-qt will report Malformed
// XML" while /serverinfo still answered; a restart fixed it. Health tells
// the clients when Sunshine is broken or down, and restarts it on request,
// never while it streams or runs an app.

// Sunshine states.
const (
	StateOK         = "ok"         // answers, no recent internal error
	StateUnhealthy  = "unhealthy"  // answers but is broken
	StateDown       = "down"       // its HTTP port does not answer
	StateRestarting = "restarting" // Sunlight restarts it
)

// Status is what GET /v1/sunshine and the sunshine.status event carry.
// Reason and BusyReason are rendered from ReasonText and BusyText in the
// client's language (Localized); the codes never change with it.
type Status struct {
	State       string     `json:"state"`
	Reason      string     `json:"reason"`
	ReasonCode  string     `json:"reason_code"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
	CanRestart  bool       `json:"can_restart"`
	BusyReason  string     `json:"busy_reason,omitempty"`
	BusyCode    string     `json:"busy_code,omitempty"`

	ReasonText i18n.Text `json:"-"`
	BusyText   i18n.Text `json:"-"`
}

// Localized returns s with its texts in lang.
func (s Status) Localized(lang string) Status {
	s.Reason = s.ReasonText.String(lang)
	s.BusyReason = s.BusyText.String(lang)
	return s
}

// Restarted is the payload of events.SunshineRestarted.
type Restarted struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Errors of Restart.
var (
	ErrNotSupported = errors.New("no way to restart Sunshine is configured")
	ErrRestarting   = errors.New("Sunshine is already restarting")
)

// BusyError is returned by Restart while Sunshine must not restart.
type BusyError struct {
	Code string
	Text i18n.Text
}

func (e *BusyError) Error() string { return "Sunshine is busy: " + e.Text.String(i18n.English) }

// Health watches Sunshine and restarts it.
type Health struct {
	ConfigDir, ConfigFile string
	// Restarter restarts Sunshine (nil: restarts are not supported).
	Restarter Restarter
	// Busy adds reasons not to restart known to Sunlight (its game sessions,
	// a queued launch); empty when none.
	Busy   func() i18n.Text
	Events *events.Broker // optional
	Log    *slog.Logger
	// Window: a logged internal error counts this long (default 15 min),
	// unless a stream started or Sunshine restarted since.
	Window time.Duration
	// BackTimeout: how long to wait for Sunshine to answer after a restart
	// (default 90 s).
	BackTimeout time.Duration

	// Test hooks.
	now      func() time.Time
	probe    func(ctx context.Context, port int) probeResult
	children func(port int) (apps []string, err error)

	mu          sync.Mutex
	restarting  bool
	restartedAt time.Time
	last        Status
	published   bool
}

const (
	defaultHealthWindow = 15 * time.Minute
	defaultBackTimeout  = 90 * time.Second
)

func (h *Health) log() *slog.Logger {
	if h.Log == nil {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return h.Log
}

func (h *Health) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *Health) watch() StreamWatch {
	return StreamWatch{ConfigDir: h.ConfigDir, ConfigFile: h.ConfigFile}
}

// Run refreshes the status every interval, publishing sunshine.status on
// each change, until ctx ends.
func (h *Health) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		h.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Refresh computes the status now (publishing it when it changed).
func (h *Health) Refresh(ctx context.Context) Status {
	st := h.compute(ctx)
	h.publish(st)
	return st
}

// publish sends sunshine.status when the state, reason or restart
// possibility changed.
func (h *Health) publish(st Status) {
	h.mu.Lock()
	changed := !h.published || st.State != h.last.State || st.ReasonCode != h.last.ReasonCode ||
		st.CanRestart != h.last.CanRestart || st.BusyCode != h.last.BusyCode
	h.last, h.published = st, true
	h.mu.Unlock()
	if changed {
		h.log().Info("sunshine status", "state", st.State, "reason", st.ReasonCode, "can_restart", st.CanRestart, "busy", st.BusyCode)
		if h.Events != nil {
			h.Events.Publish(events.SunshineStatus, st)
		}
	}
}

func (h *Health) compute(ctx context.Context) Status {
	h.mu.Lock()
	restarting, restartedAt := h.restarting, h.restartedAt
	h.mu.Unlock()
	if restarting {
		return Status{State: StateRestarting, ReasonCode: "restarting", ReasonText: i18n.New(i18n.SunshineRestarting),
			BusyCode: "restarting", BusyText: i18n.New(i18n.SunshineRestarting)}
	}
	w := h.watch()
	port := w.basePort()
	pr := h.doProbe(ctx, port)
	var st Status
	switch {
	case !pr.answered:
		st = Status{State: StateDown, ReasonCode: "not_answering", ReasonText: i18n.New(i18n.SunshineDown, port)}
	case !pr.valid:
		st = Status{State: StateUnhealthy, ReasonCode: "bad_answer", ReasonText: i18n.New(i18n.SunshineBadAnswer)}
	default:
		st = Status{State: StateOK, ReasonCode: "ok", ReasonText: i18n.New(i18n.SunshineOK)}
		if at, ok := h.logError(w, restartedAt); ok {
			at := at
			st = Status{State: StateUnhealthy, ReasonCode: "internal_error", LastErrorAt: &at,
				ReasonText: i18n.New(i18n.SunshineInternalError, at.Format("15:04"))}
		}
	}
	if h.Restarter == nil {
		st.BusyCode, st.BusyText = "not_supported", i18n.New(i18n.SunshineNotSupported)
		return st
	}
	if why := h.busy(pr, port); !why.IsZero() {
		st.BusyCode, st.BusyText = BusyCode(why), why
		return st
	}
	st.CanRestart = true
	return st
}

// BusyCode is the machine-readable code of a busy reason ("streaming",
// "stream_starting", "stream_unknown", "sunshine_app",
// "sunshine_app_unknown", "game_running", "game_starting").
func BusyCode(why i18n.Text) string {
	switch why.Key {
	case i18n.BusyStreamingLog:
		return "streaming"
	case "":
		return "busy"
	}
	return strings.TrimPrefix(why.Key, "busy.")
}

// busy says why Sunshine must not restart now (empty when it may): a
// Sunlight session or queued launch, a stream (running or starting), or an
// app Sunshine runs (its child processes, or currentgame in /serverinfo).
func (h *Health) busy(pr probeResult, port int) i18n.Text {
	if h.Busy != nil {
		if why := h.Busy(); !why.IsZero() {
			return why
		}
	}
	if streaming, why := h.watch().Streaming(); streaming {
		return why
	}
	if pr.currentGame != "" && pr.currentGame != "0" {
		return i18n.New(i18n.BusySunshineApp, "app "+pr.currentGame)
	}
	children := h.children
	if children == nil {
		children = sunshineChildren
	}
	apps, err := children(port)
	switch {
	case len(apps) > 0:
		return i18n.New(i18n.BusySunshineApp, apps[0])
	case err != nil && !pr.gameKnown:
		// The processes cannot be seen and /serverinfo did not say either.
		return i18n.New(i18n.BusySunshineAppUnknown, err.Error())
	}
	return i18n.Text{}
}

// Restart restarts Sunshine in the background (sunshine.status, then
// sunshine.restarted once it answers again). It refuses while busy.
func (h *Health) Restart(ctx context.Context) error {
	if h.Restarter == nil {
		return ErrNotSupported
	}
	h.mu.Lock()
	restarting := h.restarting
	h.mu.Unlock()
	if restarting {
		return ErrRestarting
	}
	port := h.watch().basePort()
	if why := h.busy(h.doProbe(ctx, port), port); !why.IsZero() {
		return &BusyError{Code: BusyCode(why), Text: why}
	}
	h.mu.Lock()
	if h.restarting {
		h.mu.Unlock()
		return ErrRestarting
	}
	h.restarting = true
	h.mu.Unlock()
	h.publish(h.compute(ctx))
	h.log().Info("restarting sunshine", "method", h.Restarter.String())
	go h.restart(port)
	return nil
}

func (h *Health) restart(port int) {
	back := h.BackTimeout
	if back == 0 {
		back = defaultBackTimeout
	}
	start := h.clock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	err := h.Restarter.Restart(ctx)
	cancel()
	if err == nil {
		// Wait until it answers again.
		deadline := time.Now().Add(back)
		for {
			pctx, pcancel := context.WithTimeout(context.Background(), 3*time.Second)
			pr := h.doProbe(pctx, port)
			pcancel()
			if pr.answered {
				break
			}
			if time.Now().After(deadline) {
				err = fmt.Errorf("Sunshine did not answer within %s after the restart", back)
				break
			}
			time.Sleep(time.Second)
		}
	}
	h.mu.Lock()
	h.restarting = false
	h.restartedAt = start
	h.mu.Unlock()
	res := Restarted{OK: err == nil}
	if err != nil {
		res.Error = err.Error()
		h.log().Warn("sunshine restart failed", "err", res.Error)
	} else {
		h.log().Info("sunshine restarted", "took", h.clock().Sub(start).Round(time.Second).String())
	}
	h.publish(h.compute(context.Background()))
	if h.Events != nil {
		h.Events.Publish(events.SunshineRestarted, res)
	}
}

// probeResult is what /serverinfo said.
type probeResult struct {
	answered    bool   // the HTTP port answered
	valid       bool   // with Sunshine's XML
	gameKnown   bool   // currentgame was present
	currentGame string // "0" when no app runs
}

func (h *Health) doProbe(ctx context.Context, port int) probeResult {
	if h.probe != nil {
		return h.probe(ctx, port)
	}
	return probeServerInfo(ctx, port)
}

var probeClient = &http.Client{Timeout: 3 * time.Second}

// probeServerInfo asks Sunshine's HTTP port for /serverinfo (unpaired view,
// no certificate needed).
func probeServerInfo(ctx context.Context, port int) probeResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/serverinfo", nil)
	if err != nil {
		return probeResult{}
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return probeResult{}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	return parseServerInfo(body)
}

func parseServerInfo(body []byte) probeResult {
	var root struct {
		XMLName     xml.Name `xml:"root"`
		CurrentGame *string  `xml:"currentgame"`
		State       string   `xml:"state"`
	}
	r := probeResult{answered: true}
	if err := xml.Unmarshal(body, &root); err != nil {
		return r
	}
	r.valid = true
	if root.CurrentGame != nil {
		r.gameKnown, r.currentGame = true, strings.TrimSpace(*root.CurrentGame)
	}
	if root.State == "SUNSHINE_SERVER_BUSY" && (r.currentGame == "" || r.currentGame == "0") {
		r.gameKnown, r.currentGame = true, "?"
	}
	return r
}

// Log lines that mean Sunshine is stuck, and lines that mean it works (a
// stream started after them).
var (
	logBroken  = []string{"Property tree is empty", "unexpected C++ exception"}
	logWorking = []string{"New streaming session started", "CLIENT CONNECTED"}
)

// logTail is how much of the end of the log is read.
const logTail = 512 * 1024

// logError returns the time of the last internal error in Sunshine's log
// when it still counts: within Window, after the last restart by Sunlight,
// and with no stream started since.
func (h *Health) logError(w StreamWatch, restartedAt time.Time) (time.Time, bool) {
	data, err := readTail(w.logPath(), logTail)
	if err != nil {
		return time.Time{}, false
	}
	broken, working := scanLog(data)
	window := h.Window
	if window == 0 {
		window = defaultHealthWindow
	}
	if broken.IsZero() || !broken.After(working) || broken.Before(restartedAt) || h.clock().Sub(broken) > window {
		return time.Time{}, false
	}
	return broken, true
}

// scanLog returns the times of the last "broken" and "working" lines.
func scanLog(data []byte) (broken, working time.Time) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		var t *time.Time
		switch {
		case containsAny(line, logBroken):
			t = &broken
		case containsAny(line, logWorking):
			t = &working
		default:
			continue
		}
		if at, ok := logTime(line); ok {
			*t = at
		}
	}
	return broken, working
}

func containsAny(s string, subs []string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

// logTime reads "[2026-11-30 15:50:41.134]: ..." (local time).
func logTime(line string) (time.Time, bool) {
	if len(line) < 25 || line[0] != '[' || line[24] != ']' {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05.000", line[1:24], time.Local)
	return t, err == nil
}

// readTail reads at most n bytes from the end of a file.
func readTail(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := max(0, fi.Size()-n)
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// config reads sunshine.conf ({} when missing).
func (w StreamWatch) config() map[string]string {
	if w.ConfigFile != "" {
		if b, err := os.ReadFile(w.ConfigFile); err == nil {
			return ParseConfig(b)
		}
	}
	return map[string]string{}
}

// basePort is Sunshine's base port (`port`, default 47989).
func (w StreamWatch) basePort() int {
	return basePort(w.config())
}

func basePort(conf map[string]string) int {
	if v, err := strconv.Atoi(strings.TrimSpace(conf["port"])); err == nil && v > 5 && v < 65535-21 {
		return v
	}
	return DefaultPort
}

// logPath is Sunshine's log file (`log_path`, default sunshine.log in the
// config directory).
func (w StreamWatch) logPath() string {
	return logPathOf(w.ConfigDir, w.config())
}

func logPathOf(dir string, conf map[string]string) string {
	p := conf["log_path"]
	if p == "" {
		p = "sunshine.log"
	}
	if !filepath.IsAbs(p) && !isWindowsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return p
}
