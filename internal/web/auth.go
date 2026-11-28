// Package web holds the web UI: its embedded files and its authentication
// (an admin password and cookie sessions).
//
// The web UI is the remote control of the PC: it can approve pairings and
// revoke devices, so it is an administrator. Logging in takes the web
// password (PBKDF2-SHA256 hash in <data-dir>/web.json). A session is a
// random token in an HttpOnly, Secure, SameSite=Strict cookie; requests that
// change something must also carry the session's CSRF token in a header.
package web

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CookieName is the session cookie.
const CookieName = "sunlight_session"

// CSRFHeader carries the session's CSRF token on unsafe requests.
const CSRFHeader = "X-Sunlight-CSRF"

const pbkdf2Iterations = 600_000

var (
	ErrBadPassword = errors.New("wrong password")
	ErrLocked      = errors.New("too many failed attempts, try again later")
	ErrNoPassword  = errors.New("no web password configured")
	ErrWeak        = errors.New("the password needs at least 8 characters")
)

// Session is a logged-in browser.
type Session struct {
	Token     string    `json:"-"`
	CSRF      string    `json:"csrf"`
	Addr      string    `json:"addr"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
}

type stored struct {
	Hash       string    `json:"hash"`
	Salt       string    `json:"salt"`
	Iterations int       `json:"iterations"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type failures struct {
	count int
	first time.Time
	until time.Time
}

// Auth checks the web password and keeps the sessions (in memory: a restart
// logs everyone out).
type Auth struct {
	path string
	// IdleTimeout ends sessions unused for that long (default 7 days).
	IdleTimeout time.Duration
	// MaxFailures within FailureWindow locks an address for LockFor.
	MaxFailures   int
	FailureWindow time.Duration
	LockFor       time.Duration
	now           func() time.Time

	mu       sync.Mutex
	pw       *stored
	sessions map[string]*Session
	failed   map[string]*failures
}

// Open loads <path> (web.json) if it exists.
func Open(path string) (*Auth, error) {
	a := &Auth{path: path, IdleTimeout: 7 * 24 * time.Hour, MaxFailures: 5,
		FailureWindow: 10 * time.Minute, LockFor: 10 * time.Minute, now: time.Now,
		sessions: map[string]*Session{}, failed: map[string]*failures{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	var st stored
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	if st.Hash != "" {
		a.pw = &st
	}
	return a, nil
}

// HasPassword reports whether a password is set.
func (a *Auth) HasPassword() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pw != nil
}

func derive(pw string, salt []byte, iter int) []byte {
	k, err := pbkdf2.Key(sha256.New, pw, salt, iter, 32)
	if err != nil {
		panic(err) // only for invalid parameters
	}
	return k
}

// SetPassword replaces the password and ends every session.
func (a *Auth) SetPassword(pw string) error {
	if len([]rune(pw)) < 8 {
		return ErrWeak
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	st := &stored{
		Hash:       hex.EncodeToString(derive(pw, salt, pbkdf2Iterations)),
		Salt:       hex.EncodeToString(salt),
		Iterations: pbkdf2Iterations,
		UpdatedAt:  a.now().UTC(),
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		return err
	}
	tmp := a.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, a.path); err != nil {
		return err
	}
	a.mu.Lock()
	a.pw = st
	a.sessions = map[string]*Session{}
	a.mu.Unlock()
	return nil
}

// Matches reports whether pw is the current password (constant time).
func (a *Auth) Matches(pw string) bool {
	a.mu.Lock()
	st := a.pw
	a.mu.Unlock()
	if st == nil {
		return false
	}
	salt, err1 := hex.DecodeString(st.Salt)
	want, err2 := hex.DecodeString(st.Hash)
	if err1 != nil || err2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derive(pw, salt, st.Iterations), want) == 1
}

// GeneratePassword returns a random password: four groups of four
// characters from an alphabet without look-alikes (about 80 bits).
func GeneratePassword() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 16)
	rand.Read(b)
	var sb strings.Builder
	for i, c := range b {
		if i > 0 && i%4 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(alphabet[int(c)%len(alphabet)])
	}
	return sb.String()
}

// Login checks pw for a client at addr and opens a session. Failed attempts
// lock the address for a while.
func (a *Auth) Login(pw, addr string) (*Session, error) {
	now := a.now()
	a.mu.Lock()
	if a.pw == nil {
		a.mu.Unlock()
		return nil, ErrNoPassword
	}
	if f := a.failed[addr]; f != nil && now.Before(f.until) {
		a.mu.Unlock()
		return nil, ErrLocked
	}
	a.mu.Unlock()

	if !a.Matches(pw) {
		a.mu.Lock()
		f := a.failed[addr]
		if f == nil || now.Sub(f.first) > a.FailureWindow {
			f = &failures{first: now}
			a.failed[addr] = f
		}
		f.count++
		if f.count >= a.MaxFailures {
			f.until = now.Add(a.LockFor)
			f.count, f.first = 0, now
		}
		a.mu.Unlock()
		return nil, ErrBadPassword
	}
	s := &Session{Token: token(), CSRF: token(), Addr: addr, CreatedAt: now.UTC(), LastSeen: now.UTC()}
	a.mu.Lock()
	delete(a.failed, addr)
	a.sessions[s.Token] = s
	a.mu.Unlock()
	return s, nil
}

// Session returns the live session for a cookie token and refreshes it.
func (a *Auth) Session(tok string) (Session, bool) {
	if tok == "" {
		return Session{}, false
	}
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[tok]
	if !ok {
		return Session{}, false
	}
	if now.Sub(s.LastSeen) > a.IdleTimeout {
		delete(a.sessions, tok)
		return Session{}, false
	}
	s.LastSeen = now.UTC()
	return *s, true
}

// Logout ends a session.
func (a *Auth) Logout(tok string) {
	a.mu.Lock()
	delete(a.sessions, tok)
	a.mu.Unlock()
}

// CheckCSRF compares the header value with the session's token.
func CheckCSRF(s Session, header string) bool {
	return header != "" && subtle.ConstantTimeCompare([]byte(header), []byte(s.CSRF)) == 1
}

func token() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
