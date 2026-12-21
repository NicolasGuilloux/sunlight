package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// Planner builds launch plans (provider.Registry).
type Planner interface {
	Plan(ctx context.Context, providerID, id string, env provider.SunshineEnv) (provider.LaunchPlan, error)
}

// Session states.
const (
	StateStarting = "starting" // plan sent, waiting for the game
	StateRunning  = "running"
	StateStopping = "stopping"
	// StateOrphaned: the runner disappeared without reporting the end (killed,
	// or the server restarted the connection). The game may still run.
	StateOrphaned = "orphaned"
	// StateEnded: the session is over (game.stopped; end_reason says how).
	StateEnded = "ended"
)

// Session is a game started through `sunlight launch`.
type Session struct {
	ID        string     `json:"id"`
	Provider  string     `json:"provider"`
	GameID    string     `json:"game_id"`
	Name      string     `json:"name"`
	State     string     `json:"state"`
	PID       int        `json:"pid,omitempty"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	EndReason string     `json:"end_reason,omitempty"` // exited, stopped, failed
	ExitCode  int        `json:"exit_code,omitempty"`
	Error     string     `json:"error,omitempty"`
	// ErrorCode says why a failed game failed, when known: one of the
	// Code* error constants (steam_not_responding, steam_logged_off,
	// start_timeout). Error is then rendered in the client's language.
	ErrorCode string `json:"error_code,omitempty"`
	// AttentionCode is set while the launch waits for an answer on the PC
	// (steam_waiting_user: Steam shows a dialog, such as the game's EULA,
	// on the display), with Steam's step in AttentionDetail (ShowEula) and
	// a text in the client's language in Attention. Event game.attention
	// on each change. The detail stays after the end, for the error text.
	AttentionCode   string               `json:"attention_code,omitempty"`
	AttentionDetail string               `json:"attention_detail,omitempty"`
	Attention       string               `json:"attention,omitempty"`
	Stream          provider.SunshineEnv `json:"stream"` // what Sunshine passed, without the raw vars
	// Ready: detection is over (event game.ready). ReadyReason is one of
	// the Ready* constants: a detection (the game is on screen, clients drop
	// their loading screen), or "timeout" (detection gave up: clients offer
	// to show the stream anyway). Detection says what the probes saw.
	Ready       bool       `json:"ready"`
	ReadyAt     *time.Time `json:"ready_at,omitempty"`
	ReadyReason string     `json:"ready_reason,omitempty"`
	Detection   *Detection `json:"detection,omitempty"`
}

// ReadyEvent is the payload of game.ready: the session, as in game.started
// (with ready, ready_at, ready_reason and detection), plus the reason.
type ReadyEvent struct {
	Session
	Reason string `json:"reason"`
}

// Pending is a launch requested through the API, waiting for Sunshine to
// run `sunlight launch` without arguments.
type Pending struct {
	Provider    string    `json:"provider"`
	GameID      string    `json:"game_id"`
	Name        string    `json:"name"`
	Client      string    `json:"client,omitempty"`
	RequestedAt time.Time `json:"requested_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type session struct {
	Session
	plan     provider.LaunchPlan
	runner   *conn         // nil when orphaned
	ended    chan struct{} // closed when the session is removed
	stopOnce sync.Once
	// readyTimer marks the session ready (timeout) when the runner never
	// reports it (an older runner, or detection stuck).
	readyTimer *time.Timer
	// readyExpired: the ready deadline passed before the game started; the
	// timeout waits for the start (ReadyAfterStart).
	readyExpired bool
}

// Manager tracks sessions and serves the control socket.
type Manager struct {
	Planner Planner
	Events  *events.Broker
	Log     *slog.Logger
	// PendingTTL is how long an API launch request waits for Sunshine
	// (default 2 minutes).
	PendingTTL time.Duration
	// StopTimeout bounds how long a stop waits for the runner (default 30 s).
	StopTimeout time.Duration
	// LocalStop, when set, is tried by StopGame for an orphaned session: it
	// works when the server runs where the game runs (Windows, or Sunlight
	// inside steam-headless). It reports whether game processes were found.
	LocalStop func(ctx context.Context, plan provider.LaunchPlan) (bool, error)
	// OnEnd, when set, is called with every session that ended (play
	// history), after game.stopped is published.
	OnEnd func(Session)
	// ReadyTimeout is the default deadline of ready detection, counted from
	// the launch (default DefaultReadyTimeout); a plan's timeout_seconds
	// wins. Sent to the runner with the plan.
	ReadyTimeout time.Duration
	// HideIdleCursor is sent to the runner with the plan: it hides the X
	// cursor while the game runs once the pointer is idle that long (0:
	// never).
	HideIdleCursor time.Duration
	// readyGrace is how long after ReadyTimeout the server stops waiting
	// for the runner's ready report (default 5 s; tests shorten it).
	readyGrace time.Duration

	once     sync.Once
	mu       sync.Mutex
	sessions map[string]*session
	pending  *Pending
}

func (m *Manager) init() {
	m.once.Do(func() {
		if m.Log == nil {
			m.Log = slog.Default()
		}
		if m.PendingTTL == 0 {
			m.PendingTTL = 2 * time.Minute
		}
		if m.StopTimeout == 0 {
			m.StopTimeout = 30 * time.Second
		}
		if m.ReadyTimeout <= 0 {
			m.ReadyTimeout = DefaultReadyTimeout
		}
		if m.readyGrace == 0 {
			m.readyGrace = 5 * time.Second
		}
		m.sessions = map[string]*session{}
	})
}

// Sessions lists the current sessions, oldest first.
func (m *Manager) Sessions() []Session {
	m.init()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s.Session)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// Running implements provider.SessionView.
func (m *Manager) Running(providerID, id string) bool {
	m.init()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.Provider == providerID && s.GameID == id {
			return true
		}
	}
	return false
}

// CancelLaunch drops the queued API launch of a game (any game when
// providerID is empty). It reports whether one was dropped.
func (m *Manager) CancelLaunch(providerID, id string) (Pending, bool) {
	m.init()
	m.mu.Lock()
	p := m.pending
	if p == nil || time.Now().After(p.ExpiresAt) || (providerID != "" && (p.Provider != providerID || p.GameID != id)) {
		m.mu.Unlock()
		return Pending{}, false
	}
	m.pending = nil
	m.mu.Unlock()
	m.Events.Publish(events.LaunchCancelled, *p)
	return *p, true
}

// PendingLaunch returns the queued API launch, if any and not expired.
func (m *Manager) PendingLaunch() (Pending, bool) {
	m.init()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil || time.Now().After(m.pending.ExpiresAt) {
		m.pending = nil
		return Pending{}, false
	}
	return *m.pending, true
}

// RequestLaunch queues a launch for the next `sunlight launch` without
// arguments (the generic Sunshine app). The plan is built once now, so an
// uninstalled or unknown game fails here rather than in the stream.
func (m *Manager) RequestLaunch(ctx context.Context, providerID, id, client string) (Pending, error) {
	return m.RequestLaunchFor(ctx, providerID, id, client, 0)
}

// Bounds of the wait a client can ask for in RequestLaunchFor.
const (
	MinPendingTTL = 10 * time.Second
	MaxPendingTTL = 10 * time.Minute
)

// RequestLaunchFor is RequestLaunch with how long the request waits for
// Sunshine (0: PendingTTL), kept between MinPendingTTL and MaxPendingTTL.
func (m *Manager) RequestLaunchFor(ctx context.Context, providerID, id, client string, ttl time.Duration) (Pending, error) {
	m.init()
	switch {
	case ttl == 0:
		ttl = m.PendingTTL
	case ttl < MinPendingTTL:
		ttl = MinPendingTTL
	case ttl > MaxPendingTTL:
		ttl = MaxPendingTTL
	}
	plan, err := m.Planner.Plan(ctx, providerID, id, provider.SunshineEnv{})
	if err != nil {
		return Pending{}, err
	}
	now := time.Now().UTC()
	p := Pending{Provider: providerID, GameID: id, Name: plan.Name, Client: client,
		RequestedAt: now, ExpiresAt: now.Add(ttl)}
	m.mu.Lock()
	m.pending = &p
	m.mu.Unlock()
	m.Events.Publish(events.LaunchRequested, p)
	return p, nil
}

var errNoPending = errors.New("no pending launch: start the game from Moonshine, or run `sunlight launch <provider> <id>`")

func (m *Manager) takePending() (Pending, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pending
	m.pending = nil
	if p == nil || time.Now().After(p.ExpiresAt) {
		return Pending{}, errNoPending
	}
	return *p, nil
}

// StopGame asks the runner of a game to stop it (API). An empty id stops
// every session of the provider, an empty provider every session.
func (m *Manager) StopGame(ctx context.Context, providerID, id string) (int, error) {
	m.init()
	targets := m.match(providerID, id)
	if len(targets) == 0 {
		return 0, provider.ErrNotRunning
	}
	stopped := 0
	var errs []error
	for _, s := range targets {
		if m.stopViaRunner(ctx, s) {
			stopped++
			continue
		}
		// Orphaned: no runner to ask.
		if m.LocalStop == nil {
			errs = append(errs, fmt.Errorf("%s: no runner attached; run `sunlight stop` where the game runs", s.Name))
			continue
		}
		found, err := m.LocalStop(ctx, s.plan)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
		case !found:
			errs = append(errs, fmt.Errorf("%s: no runner attached and no game process found here; run `sunlight stop` where the game runs", s.Name))
		default:
			stopped++
			m.end(s, "stopped", 0, "", "", "")
		}
	}
	if stopped == 0 && len(errs) > 0 {
		return 0, errors.Join(errs...)
	}
	return stopped, nil
}

func (m *Manager) match(providerID, id string) []*session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*session
	for _, s := range m.sessions {
		if (providerID == "" || s.Provider == providerID) && (id == "" || s.GameID == id) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// stopViaRunner sends stop to the session's runner and waits for the end. It
// returns false when the session has no runner.
func (m *Manager) stopViaRunner(ctx context.Context, s *session) bool {
	m.mu.Lock()
	r := s.runner
	if r != nil && s.State != StateStopping {
		s.State = StateStopping
		snap := s.Session
		m.mu.Unlock()
		m.Events.Publish(events.GameStopping, snap)
	} else {
		m.mu.Unlock()
	}
	if r == nil {
		return false
	}
	s.stopOnce.Do(func() {
		if err := r.send(Message{Type: MsgStop, Session: s.ID}); err != nil {
			m.Log.Warn("send stop to runner", "session", s.ID, "err", err)
		}
	})
	ctx, cancel := context.WithTimeout(ctx, m.StopTimeout)
	defer cancel()
	select {
	case <-s.ended:
	case <-ctx.Done():
		m.Log.Warn("runner did not confirm the stop in time", "session", s.ID, "game", s.Name)
	}
	return true
}

func (m *Manager) end(s *session, reason string, code int, errMsg, errCode, errDetail string) {
	m.mu.Lock()
	if _, ok := m.sessions[s.ID]; !ok {
		m.mu.Unlock()
		return
	}
	delete(m.sessions, s.ID)
	if s.readyTimer != nil {
		s.readyTimer.Stop()
	}
	now := time.Now().UTC()
	s.EndedAt, s.EndReason, s.ExitCode, s.Error, s.ErrorCode = &now, reason, code, errMsg, errCode
	s.State, s.AttentionCode, s.Attention = StateEnded, "", ""
	if errDetail != "" {
		s.AttentionDetail = errDetail
	}
	snap := s.Session
	close(s.ended)
	m.mu.Unlock()
	m.Log.Info("game ended", "provider", s.Provider, "id", s.GameID, "name", s.Name, "reason", reason, "err", errMsg)
	m.Events.Publish(events.GameStopped, snap)
	if m.OnEnd != nil {
		m.OnEnd(snap)
	}
}

// markReady records the end of ready detection for s and publishes
// game.ready, once per session.
func (m *Manager) markReady(s *session, reason string, d *Detection) {
	if !validReason(reason) {
		reason = ReadyTimeout // unknown report: not a detection
	}
	m.mu.Lock()
	if _, ok := m.sessions[s.ID]; !ok || s.Ready {
		m.mu.Unlock()
		return
	}
	if reason == ReadyTimeout && s.State == StateStarting {
		// The game is not running yet: ready now would show a session that
		// never started as ready. Wait for the start (MsgStarted).
		s.readyExpired = true
		if s.readyTimer != nil {
			s.readyTimer.Stop()
		}
		m.mu.Unlock()
		m.Log.Info("ready deadline passed before the game started", "provider", s.Provider, "id", s.GameID, "name", s.Name)
		return
	}
	now := time.Now().UTC()
	s.Ready, s.ReadyAt, s.ReadyReason, s.Detection = true, &now, reason, d
	if s.readyTimer != nil {
		s.readyTimer.Stop()
	}
	snap := s.Session
	m.mu.Unlock()
	m.Log.Info("game on screen", "provider", s.Provider, "id", s.GameID, "name", s.Name,
		"reason", reason, "after", now.Sub(s.StartedAt).Round(100*time.Millisecond).String())
	m.Events.Publish(events.GameReady, ReadyEvent{Session: snap, Reason: reason})
}

// ---------------------------------------------------------------------------
// Control socket

// Serve accepts control connections until ctx is cancelled.
func (m *Manager) Serve(ctx context.Context, ln net.Listener) error {
	m.init()
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go m.handle(ctx, newConn(c))
	}
}

func (m *Manager) handle(ctx context.Context, c *conn) {
	defer c.Close()
	c.c.SetReadDeadline(time.Now().Add(10 * time.Second))
	msg, err := c.recv()
	if err != nil {
		if !errors.Is(err, io.EOF) {
			m.Log.Debug("control: read request", "err", err)
		}
		return
	}
	c.c.SetReadDeadline(time.Time{})
	switch msg.Type {
	case MsgLaunch:
		m.handleLaunch(ctx, c, msg)
	case MsgStop:
		m.handleStop(ctx, c, msg)
	case MsgWrapper:
		c.send(Message{Type: MsgOK, Command: m.wrapper(msg.Provider, msg.ID)})
	default:
		c.send(Message{Type: MsgError, Code: CodeBadRequest, Error: "unknown request " + msg.Type})
	}
}

// wrapper is the LaunchPlan.Wrapper of the session of providerID/id that a
// runner follows, nil when there is none.
func (m *Manager) wrapper(providerID, id string) []string {
	m.init()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.Provider == providerID && s.GameID == id && s.runner != nil {
			return s.plan.Wrapper
		}
	}
	return nil
}

func sendErr(c *conn, err error) {
	c.send(Message{Type: MsgError, Code: errorCode(err), Error: err.Error()})
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *Manager) handleLaunch(ctx context.Context, c *conn, msg Message) {
	providerID, id := msg.Provider, msg.ID
	if providerID == "" && id == "" {
		p, err := m.takePending()
		if err != nil {
			sendErr(c, err)
			return
		}
		providerID, id = p.Provider, p.GameID
	} else if providerID == "" || id == "" {
		sendErr(c, fmt.Errorf("%w: launch needs both a provider and a game id", provider.ErrInvalidID))
		return
	}
	env := provider.ParseSunshineEnv(msg.Env)
	plan, err := m.Planner.Plan(ctx, providerID, id, env)
	if err != nil {
		m.Log.Warn("launch refused", "provider", providerID, "id", id, "err", err)
		sendErr(c, err)
		return
	}
	stream := env
	stream.Vars = nil
	s := &session{
		Session: Session{ID: newID(), Provider: providerID, GameID: id, Name: plan.Name,
			State: StateStarting, StartedAt: time.Now().UTC(), Stream: stream},
		plan: plan, runner: c, ended: make(chan struct{}),
	}
	m.mu.Lock()
	var superseded []*session
	for _, old := range m.sessions {
		if old.Provider == providerID && old.GameID == id && old.runner == nil {
			superseded = append(superseded, old)
		}
	}
	m.sessions[s.ID] = s
	m.mu.Unlock()
	for _, old := range superseded {
		m.end(old, "superseded", 0, "", "", "")
	}
	readyTimeout := m.ReadyTimeout
	if plan.Ready.TimeoutSeconds > 0 {
		readyTimeout = time.Duration(plan.Ready.TimeoutSeconds) * time.Second
	}
	if err := c.send(Message{Type: MsgPlan, Plan: &plan, Session: s.ID, ReadyTimeoutMS: readyTimeout.Milliseconds(), HideCursorMS: m.HideIdleCursor.Milliseconds()}); err != nil {
		m.end(s, "failed", 0, "runner went away before the plan", "", "")
		return
	}
	m.mu.Lock()
	s.readyTimer = time.AfterFunc(readyTimeout+m.readyGrace, func() {
		m.markReady(s, ReadyTimeout, &Detection{Match: plan.Ready.Effective().Match, ElapsedMS: (readyTimeout + m.readyGrace).Milliseconds(),
			Error: "sunlight launch did not report (an older binary?)"})
	})
	m.mu.Unlock()
	m.Log.Info("launching game", "provider", providerID, "id", id, "name", plan.Name,
		"resolution", fmt.Sprintf("%dx%d@%d", env.Width, env.Height, env.FPS), "hdr", env.HDR, "session", s.ID)
	m.Events.Publish(events.GameStarting, s.Session)

	for {
		in, err := c.recv()
		if err != nil {
			m.mu.Lock()
			_, still := m.sessions[s.ID]
			if still {
				s.runner, s.State = nil, StateOrphaned
			}
			m.mu.Unlock()
			if still {
				m.Log.Warn("runner disconnected without reporting the end; session kept as orphaned",
					"session", s.ID, "game", s.Name, "err", err)
			}
			return
		}
		switch in.Type {
		case MsgStarted:
			m.mu.Lock()
			s.PID = in.PID
			s.plan.Watch.PID = in.PID
			if s.State == StateStarting {
				s.State = StateRunning
			}
			s.AttentionCode, s.Attention = "", ""
			if s.readyExpired && !s.Ready {
				// The runner gives the probes ReadyAfterStart; this is the
				// fallback when it does not report.
				s.readyExpired = false
				grace := ReadyAfterStart + m.readyGrace
				s.readyTimer = time.AfterFunc(grace, func() {
					m.markReady(s, ReadyTimeout, &Detection{Match: s.plan.Ready.Effective().Match, ElapsedMS: grace.Milliseconds(),
						Error: "sunlight launch did not report (an older binary?)"})
				})
			}
			snap := s.Session
			m.mu.Unlock()
			m.Events.Publish(events.GameStarted, snap)
		case MsgReady:
			m.markReady(s, in.Reason, in.Detection)
		case MsgAttention:
			m.mu.Lock()
			if _, ok := m.sessions[s.ID]; !ok || (s.AttentionCode == in.Code && (in.Code == "" || s.AttentionDetail == in.Detail)) {
				m.mu.Unlock()
				continue
			}
			s.AttentionCode = in.Code
			if in.Code != "" {
				s.AttentionDetail = in.Detail
			}
			snap := s.Session
			m.mu.Unlock()
			m.Log.Info("launch attention", "provider", s.Provider, "id", s.GameID, "name", s.Name, "code", in.Code, "detail", in.Detail)
			m.Events.Publish(events.GameAttention, snap)
		case MsgEnded:
			m.end(s, in.Reason, in.ExitCode, in.Error, in.Code, in.Detail)
			c.send(Message{Type: MsgOK})
			return
		}
	}
}

// handleStop serves `sunlight stop`: live sessions are stopped through their
// runner; orphaned ones are handed back to the caller, which runs where the
// game runs, as a plan to stop locally.
func (m *Manager) handleStop(ctx context.Context, c *conn, msg Message) {
	targets := m.match(msg.Provider, msg.ID)
	if len(targets) == 0 {
		sendErr(c, provider.ErrNotRunning)
		return
	}
	stopped := 0
	for _, s := range targets {
		if m.stopViaRunner(ctx, s) {
			stopped++
			continue
		}
		plan := s.plan
		if err := c.send(Message{Type: MsgPlan, Plan: &plan, Session: s.ID}); err != nil {
			return
		}
		c.c.SetReadDeadline(time.Now().Add(m.StopTimeout))
		reply, err := c.recv()
		c.c.SetReadDeadline(time.Time{})
		if err != nil || reply.Type != MsgStopped {
			return
		}
		m.end(s, "stopped", 0, reply.Error, "", "")
		stopped++
	}
	c.send(Message{Type: MsgOK, Stopped: stopped})
}
