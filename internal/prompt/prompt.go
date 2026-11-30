// Package prompt lets a provider ask the user a question during an
// operation, for example which library to install a game into. The question
// is published to every client (GET /v1/prompts, SSE prompt.created); the
// first valid answer wins, and the provider waiting in Ask (or Ticket.Wait)
// gets it. A cancelled or expired prompt aborts the operation that asked.
package prompt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
)

// Kind of prompt.
type Kind string

const (
	KindChoice  Kind = "choice"  // pick one of the options
	KindConfirm Kind = "confirm" // options "ok" and "cancel"
)

// State of a prompt.
type State string

const (
	StateOpen      State = "open"
	StateAnswered  State = "answered"
	StateCancelled State = "cancelled" // by a client (POST .../cancel) or by the operation
	StateExpired   State = "expired"
)

// Option ids of confirm prompts.
const (
	OptionOK     = "ok"
	OptionCancel = "cancel"
)

// DefaultTTL is how long a prompt stays open without an answer.
const DefaultTTL = 10 * time.Minute

// Option is one possible answer.
//
// The *Text fields, when set, are the translatable form of the strings next
// to them: the manager fills the strings from them (in its language), and
// Localized renders them in a client's language.
type Option struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Detail         string `json:"detail,omitempty"`
	Recommended    bool   `json:"recommended,omitempty"`
	Disabled       bool   `json:"disabled,omitempty"`
	DisabledReason string `json:"disabled_reason,omitempty"`

	LabelText          *i18n.Text `json:"-"`
	DetailText         *i18n.Text `json:"-"`
	DisabledReasonText *i18n.Text `json:"-"`
}

// Prompt is a question asked by a provider. Providers fill Provider,
// GameID, GameName, Kind, Title, Message and Options; the manager sets the
// rest.
type Prompt struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	GameID    string    `json:"game_id,omitempty"`
	GameName  string    `json:"game_name,omitempty"`
	Kind      Kind      `json:"kind"`
	Title     string    `json:"title"`
	Message   string    `json:"message,omitempty"`
	Options   []Option  `json:"options"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	State     State     `json:"state"`
	Answer    string    `json:"answer,omitempty"`

	// TitleText and MessageText: see Option.
	TitleText   *i18n.Text `json:"-"`
	MessageText *i18n.Text `json:"-"`
}

// Localized returns a copy of p with its texts in lang.
func (p Prompt) Localized(lang string) Prompt {
	p = clonePrompt(p)
	render(&p.Title, p.TitleText, lang)
	render(&p.Message, p.MessageText, lang)
	for i := range p.Options {
		o := &p.Options[i]
		render(&o.Label, o.LabelText, lang)
		render(&o.Detail, o.DetailText, lang)
		render(&o.DisabledReason, o.DisabledReasonText, lang)
	}
	return p
}

// LocalizedList localizes each prompt.
func LocalizedList(ps []Prompt, lang string) []Prompt {
	out := make([]Prompt, len(ps))
	for i, p := range ps {
		out[i] = p.Localized(lang)
	}
	return out
}

func render(s *string, t *i18n.Text, lang string) {
	if t != nil {
		*s = t.String(lang)
	}
}

// option returns the option with id.
func (p Prompt) option(id string) (Option, bool) {
	for _, o := range p.Options {
		if o.ID == id {
			return o, true
		}
	}
	return Option{}, false
}

// Created is the payload of events.PromptCreated.
type Created struct {
	Prompt Prompt `json:"prompt"`
}

// Closed is the payload of events.PromptClosed.
type Closed struct {
	ID     string `json:"id"`
	State  State  `json:"state"`
	Answer string `json:"answer,omitempty"`
}

// Errors.
var (
	ErrNotFound      = errors.New("prompt not found")
	ErrClosed        = errors.New("prompt is no longer open")
	ErrInvalidOption = errors.New("unknown or disabled option")
	ErrInvalid       = errors.New("invalid prompt")
	ErrCancelled     = errors.New("prompt cancelled")
	ErrExpired       = errors.New("prompt expired")
)

// Prompter is what providers use to ask questions.
type Prompter interface {
	// Open publishes p and returns at once; wait for the answer with the
	// ticket (operations that answer their API call before the question is
	// answered, like an install).
	Open(p Prompt) (*Ticket, error)
	// Ask publishes p and blocks until it is answered (the option id),
	// cancelled (ErrCancelled), expired (ErrExpired) or ctx is done (the
	// prompt is then cancelled).
	Ask(ctx context.Context, p Prompt) (string, error)
}

// Manager keeps the prompts. The zero value is not usable: set the fields
// you need and use it (Events and Log are optional).
type Manager struct {
	Events *events.Broker
	Log    *slog.Logger
	// TTL is how long a prompt stays open (DefaultTTL when 0).
	TTL time.Duration
	// Keep is how long a closed prompt can still be read by id, so a late
	// answer gets prompt_closed rather than prompt_not_found (1 h when 0).
	Keep time.Duration
	// Language of the strings of a prompt as stored (from its *Text fields;
	// the API renders them again in each client's language):
	// "fr" or anything else for English.
	Language string

	mu      sync.Mutex
	prompts map[string]*entry
}

type entry struct {
	p        Prompt
	done     chan struct{}
	timer    *time.Timer
	closedAt time.Time
}

// NewManager returns a manager publishing on broker.
func NewManager(broker *events.Broker, language string, log *slog.Logger) *Manager {
	return &Manager{Events: broker, Language: language, Log: log}
}

func (m *Manager) log() *slog.Logger {
	if m.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return m.Log
}

func (m *Manager) ttl() time.Duration {
	if m.TTL > 0 {
		return m.TTL
	}
	return DefaultTTL
}

func (m *Manager) keep() time.Duration {
	if m.Keep > 0 {
		return m.Keep
	}
	return time.Hour
}

func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// confirmOptions are the options of a confirm prompt, in the server
// language.
func (m *Manager) confirmOptions() []Option {
	return []Option{
		{ID: OptionOK, LabelText: i18n.New(i18n.PromptOK).Ptr(), Recommended: true},
		{ID: OptionCancel, LabelText: i18n.New(i18n.PromptCancel).Ptr()},
	}
}

func (m *Manager) normalize(p Prompt) (Prompt, error) {
	if p.Kind == KindConfirm && len(p.Options) == 0 {
		p.Options = m.confirmOptions()
	}
	// The strings, in the server language, for the clients that get the
	// prompt as it is (MCP, logs).
	p = p.Localized(m.Language)
	if p.Provider == "" {
		return p, fmt.Errorf("%w: no provider", ErrInvalid)
	}
	if strings.TrimSpace(p.Title) == "" {
		return p, fmt.Errorf("%w: no title", ErrInvalid)
	}
	switch p.Kind {
	case "":
		p.Kind = KindChoice
	case KindChoice, KindConfirm:
	default:
		return p, fmt.Errorf("%w: kind %q is not choice or confirm", ErrInvalid, p.Kind)
	}
	if p.Kind == KindConfirm {
		if len(p.Options) == 0 {
			p.Options = m.confirmOptions()
		}
		if len(p.Options) != 2 || p.Options[0].ID != OptionOK || p.Options[1].ID != OptionCancel {
			return p, fmt.Errorf("%w: confirm prompts have the options ok and cancel", ErrInvalid)
		}
	}
	if len(p.Options) == 0 {
		return p, fmt.Errorf("%w: no options", ErrInvalid)
	}
	seen := map[string]bool{}
	opts := make([]Option, len(p.Options))
	for i, o := range p.Options {
		if o.ID == "" || o.Label == "" {
			return p, fmt.Errorf("%w: option %d needs an id and a label", ErrInvalid, i)
		}
		if seen[o.ID] {
			return p, fmt.Errorf("%w: duplicate option %q", ErrInvalid, o.ID)
		}
		seen[o.ID] = true
		if !o.Disabled {
			o.DisabledReason = ""
		}
		opts[i] = o
	}
	p.Options = opts
	return p, nil
}

// Open publishes p (prompt.created) and returns its ticket.
func (m *Manager) Open(p Prompt) (*Ticket, error) {
	p, err := m.normalize(p)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	p.ID = newID()
	p.CreatedAt, p.ExpiresAt = now, now.Add(m.ttl())
	p.State, p.Answer = StateOpen, ""
	e := &entry{p: p, done: make(chan struct{})}

	m.mu.Lock()
	if m.prompts == nil {
		m.prompts = map[string]*entry{}
	}
	m.purgeLocked(now)
	m.prompts[p.ID] = e
	e.timer = time.AfterFunc(m.ttl(), func() { m.close(p.ID, StateExpired, "", "") })
	m.mu.Unlock()

	m.log().Info("prompt opened", "id", p.ID, "provider", p.Provider, "game", p.GameID, "title", p.Title, "options", len(p.Options))
	m.Events.Publish(events.PromptCreated, Created{Prompt: clonePrompt(p)})
	return &Ticket{m: m, id: p.ID, done: e.done}, nil
}

// Ask publishes p and waits for the answer (see Prompter).
func (m *Manager) Ask(ctx context.Context, p Prompt) (string, error) {
	t, err := m.Open(p)
	if err != nil {
		return "", err
	}
	return t.Wait(ctx)
}

// purgeLocked forgets prompts closed for longer than Keep.
func (m *Manager) purgeLocked(now time.Time) {
	for id, e := range m.prompts {
		if e.p.State != StateOpen && now.Sub(e.closedAt) > m.keep() {
			delete(m.prompts, id)
		}
	}
}

// List returns the open prompts, oldest first.
func (m *Manager) List() []Prompt {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Prompt{}
	for _, e := range m.prompts {
		if e.p.State == StateOpen {
			out = append(out, clonePrompt(e.p))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Get returns a prompt, open or recently closed.
func (m *Manager) Get(id string) (Prompt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.prompts[id]
	if !ok {
		return Prompt{}, ErrNotFound
	}
	return clonePrompt(e.p), nil
}

// Answer answers prompt id with option; by names who answered (logs). The
// first valid answer wins: later ones get ErrClosed, with the prompt as it
// was closed.
func (m *Manager) Answer(id, option, by string) (Prompt, error) {
	m.mu.Lock()
	e, ok := m.prompts[id]
	if !ok {
		m.mu.Unlock()
		return Prompt{}, ErrNotFound
	}
	if e.p.State != StateOpen {
		p := clonePrompt(e.p)
		m.mu.Unlock()
		return p, ErrClosed
	}
	o, ok := e.p.option(option)
	if !ok || o.Disabled {
		p := clonePrompt(e.p)
		m.mu.Unlock()
		if ok {
			return p, fmt.Errorf("%w: %q is disabled (%s)", ErrInvalidOption, option, o.DisabledReason)
		}
		return p, fmt.Errorf("%w: %q", ErrInvalidOption, option)
	}
	m.mu.Unlock()
	return m.close(id, StateAnswered, option, by)
}

// Cancel cancels prompt id: the operation that asked is aborted.
func (m *Manager) Cancel(id, by string) (Prompt, error) {
	return m.close(id, StateCancelled, "", by)
}

// close moves an open prompt to state; ErrClosed when it was already closed.
func (m *Manager) close(id string, state State, answer, by string) (Prompt, error) {
	m.mu.Lock()
	e, ok := m.prompts[id]
	if !ok {
		m.mu.Unlock()
		return Prompt{}, ErrNotFound
	}
	if e.p.State != StateOpen {
		p := clonePrompt(e.p)
		m.mu.Unlock()
		return p, ErrClosed
	}
	e.p.State, e.p.Answer = state, answer
	e.closedAt = time.Now()
	if e.timer != nil {
		e.timer.Stop()
	}
	close(e.done)
	p := clonePrompt(e.p)
	m.mu.Unlock()

	m.log().Info("prompt closed", "id", id, "state", state, "answer", answer, "by", by)
	m.Events.Publish(events.PromptClosed, Closed{ID: id, State: state, Answer: answer})
	return p, nil
}

func clonePrompt(p Prompt) Prompt {
	p.Options = append([]Option(nil), p.Options...)
	return p
}

// Ticket is an open prompt seen from the provider that asked.
type Ticket struct {
	m    *Manager
	id   string
	done chan struct{}
}

// ID is the prompt id.
func (t *Ticket) ID() string { return t.id }

// Prompt returns the prompt as it is now.
func (t *Ticket) Prompt() Prompt {
	p, _ := t.m.Get(t.id)
	return p
}

// Done is closed when the prompt is closed (answered, cancelled, expired).
func (t *Ticket) Done() <-chan struct{} { return t.done }

// Wait blocks until the prompt is closed and returns the chosen option, or
// ErrCancelled / ErrExpired. When ctx is done first, the prompt is
// cancelled and ctx.Err() returned.
func (t *Ticket) Wait(ctx context.Context) (string, error) {
	select {
	case <-t.done:
	case <-ctx.Done():
		if _, err := t.m.close(t.id, StateCancelled, "", "operation"); err == nil {
			return "", ctx.Err()
		}
		// Closed meanwhile: report what happened.
	}
	return t.result()
}

func (t *Ticket) result() (string, error) {
	p, err := t.m.Get(t.id)
	if err != nil {
		return "", ErrCancelled
	}
	switch p.State {
	case StateAnswered:
		return p.Answer, nil
	case StateExpired:
		return "", ErrExpired
	default:
		return "", ErrCancelled
	}
}

// Answer answers the prompt on behalf of the operation (the user chose
// through another way, for example install {"library"} while the prompt
// is open).
func (t *Ticket) Answer(option, by string) error {
	_, err := t.m.Answer(t.id, option, by)
	return err
}

// Cancel closes the prompt as cancelled because the operation was aborted
// (for example the install was cancelled from the game page). It does
// nothing when the prompt is already closed.
func (t *Ticket) Cancel(by string) {
	_, _ = t.m.close(t.id, StateCancelled, "", by)
}
