// Package auth implements Sunshine-style pairing and long-lived bearer tokens.
//
// Flow: Moonshine generates a PIN, shows it, and calls POST /v1/pair with its
// name and the PIN. The request stays pending until the owner of the PC
// approves the same PIN locally (`sunlight pair approve <PIN>`, which talks
// to the loopback-only admin API). Moonshine polls GET /v1/pair/{id}; once
// approved it receives a random token exactly once and stores it in the
// Keychain. Only the SHA-256 of tokens is kept on disk.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Errors returned by the manager.
var (
	ErrInvalidPIN     = errors.New("pin must be 4 to 8 digits")
	ErrInvalidName    = errors.New("client name must be 1 to 64 printable characters")
	ErrTooManyPending = errors.New("too many pending pairing requests, try again later")
	ErrNotFound       = errors.New("no such pairing request or client")
	ErrAmbiguous      = errors.New("several pending requests use this PIN, approve by id")
	// PairStatus distinguishes why a request is gone.
	ErrPairDenied  = errors.New("the pairing request was rejected on the PC")
	ErrPairExpired = errors.New("the pairing request expired")
)

// forgetAfter is how long a denied or expired request id is remembered, so
// a client polling it learns why it is gone.
const forgetAfter = time.Hour

// Client is a paired device.
type Client struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	TokenHash string    `json:"token_sha256,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen,omitzero"`
	Addr      string    `json:"addr,omitempty"` // address it paired from
}

// PairRequest is a pending pairing.
type PairRequest struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Addr      string    `json:"addr"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Approved  bool      `json:"approved"`

	pin      string
	token    string
	clientID string
}

type state struct {
	ServerID string   `json:"server_id"`
	Clients  []Client `json:"clients"`
}

// Manager stores clients and pending requests.
type Manager struct {
	path string
	now  func() time.Time

	// PairTTL is how long a request stays valid (default 5 minutes).
	PairTTL time.Duration
	// MaxPending limits concurrent requests (default 5).
	MaxPending int

	mu       sync.Mutex
	st       state
	pending  map[string]*PairRequest
	gone     map[string]goneRequest // denied or expired request ids
	lastSave time.Time
	onRevoke []func(clientID string)
}

type goneRequest struct {
	err error // ErrPairDenied or ErrPairExpired
	at  time.Time
}

// OnRevoke registers f, called with the id of every revoked client after
// its token stopped working (to close its open event streams).
func (m *Manager) OnRevoke(f func(clientID string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onRevoke = append(m.onRevoke, f)
}

// Open loads (or creates) the state file.
func Open(path string) (*Manager, error) {
	m := &Manager{path: path, now: time.Now, PairTTL: 5 * time.Minute, MaxPending: 5, pending: map[string]*PairRequest{}, gone: map[string]goneRequest{}}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &m.st); err != nil {
			return nil, fmt.Errorf("auth: %s: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	if m.st.ServerID == "" {
		m.st.ServerID = randomHex(16)
		if err := m.save(); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// ServerID is a stable random identifier of this Sunlight instance.
func (m *Manager) ServerID() string { return m.st.ServerID }

var pinRe = regexp.MustCompile(`^[0-9]{4,8}$`)

// StartPairing registers a request from a client showing pin.
func (m *Manager) StartPairing(name, pin, addr string) (PairRequest, error) {
	name = strings.TrimSpace(name)
	if !pinRe.MatchString(pin) {
		return PairRequest{}, ErrInvalidPIN
	}
	if name == "" || len(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return PairRequest{}, ErrInvalidName
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expire()
	if len(m.pending) >= m.MaxPending {
		return PairRequest{}, ErrTooManyPending
	}
	now := m.now()
	req := &PairRequest{ID: randomHex(16), Name: name, Addr: addr, CreatedAt: now, ExpiresAt: now.Add(m.PairTTL), pin: pin}
	m.pending[req.ID] = req
	return *req, nil
}

// PairStatus reports a request's status. When approved, the token is
// returned once and the request is forgotten. A request that is gone
// returns ErrPairDenied, ErrPairExpired (remembered for an hour), or
// ErrNotFound.
func (m *Manager) PairStatus(id string) (approved bool, token string, clientID string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expire()
	req, ok := m.pending[id]
	if !ok {
		if g, ok := m.gone[id]; ok {
			return false, "", "", g.err
		}
		return false, "", "", ErrNotFound
	}
	if !req.Approved {
		return false, "", "", nil
	}
	delete(m.pending, id)
	return true, req.token, req.clientID, nil
}

// Pending lists requests waiting for approval.
func (m *Manager) Pending() []PairRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expire()
	var out []PairRequest
	for _, r := range m.pending {
		if !r.Approved {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// Approve accepts the pending request matching pin (and id, if given). The
// client is created immediately; its token waits for the client to poll.
func (m *Manager) Approve(pin, id string) (Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expire()
	var match *PairRequest
	for _, r := range m.pending {
		if r.Approved || subtle.ConstantTimeCompare([]byte(r.pin), []byte(pin)) != 1 {
			continue
		}
		if id != "" && r.ID != id {
			continue
		}
		if match != nil {
			return Client{}, ErrAmbiguous
		}
		match = r
	}
	if match == nil {
		return Client{}, ErrNotFound
	}
	token := randomHex(32)
	c := Client{ID: randomHex(8), Name: match.Name, TokenHash: hashToken(token), CreatedAt: m.now(), Addr: match.Addr}
	m.st.Clients = append(m.st.Clients, c)
	if err := m.save(); err != nil {
		m.st.Clients = m.st.Clients[:len(m.st.Clients)-1]
		return Client{}, err
	}
	match.Approved, match.token, match.clientID = true, token, c.ID
	// Leave time for the client to fetch its token.
	match.ExpiresAt = m.now().Add(m.PairTTL)
	return c, nil
}

// Deny drops a pending request.
func (m *Manager) Deny(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.pending[id]; !ok {
		return ErrNotFound
	}
	delete(m.pending, id)
	m.gone[id] = goneRequest{err: ErrPairDenied, at: m.now()}
	return nil
}

// Cancel drops a pending request on behalf of the client that made it (it
// knows the request id). An approved, denied, expired or unknown request
// returns ErrNotFound.
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expire()
	req, ok := m.pending[id]
	if !ok || req.Approved {
		return ErrNotFound
	}
	delete(m.pending, id)
	return nil
}

// Authenticate checks a bearer token.
func (m *Manager) Authenticate(token string) (Client, bool) {
	if token == "" {
		return Client{}, false
	}
	h := hashToken(token)
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.st.Clients {
		c := &m.st.Clients[i]
		if subtle.ConstantTimeCompare([]byte(c.TokenHash), []byte(h)) == 1 {
			now := m.now()
			c.LastSeen = now
			if now.Sub(m.lastSave) > time.Minute {
				_ = m.save() // best effort, last_seen is informative
			}
			return *c, true
		}
	}
	return Client{}, false
}

// Clients lists paired clients.
func (m *Manager) Clients() []Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Client(nil), m.st.Clients...)
}

// Revoke removes a client; its token stops working immediately, and the
// OnRevoke listeners are called.
func (m *Manager) Revoke(id string) error {
	m.mu.Lock()
	found := false
	var err error
	for i, c := range m.st.Clients {
		if c.ID == id {
			m.st.Clients = append(m.st.Clients[:i], m.st.Clients[i+1:]...)
			found, err = true, m.save()
			break
		}
	}
	listeners := append([]func(string){}, m.onRevoke...)
	m.mu.Unlock()
	if !found {
		return ErrNotFound
	}
	for _, f := range listeners {
		f(id)
	}
	return err
}

func (m *Manager) expire() {
	now := m.now()
	for id, r := range m.pending {
		if now.After(r.ExpiresAt) {
			delete(m.pending, id)
			m.gone[id] = goneRequest{err: ErrPairExpired, at: now}
		}
	}
	for id, g := range m.gone {
		if now.Sub(g.at) > forgetAfter {
			delete(m.gone, id)
		}
	}
}

// save writes the state atomically with owner-only permissions.
func (m *Manager) save() error {
	data, err := json.MarshalIndent(m.st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.path); err != nil {
		return err
	}
	m.lastSave = m.now()
	return nil
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// NewSecret returns a random hex secret (used for the admin token).
func NewSecret() string { return randomHex(32) }
