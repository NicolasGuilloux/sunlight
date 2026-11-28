package web

import (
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

// TokenPrefix starts every MCP token, so they are easy to recognize.
const TokenPrefix = "slmcp_"

// Token is an access token for the MCP server, created from the web UI. It
// is an administrator credential: an AI holding it can change providers,
// whose commands run when a game starts.
type Token struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Hash      string    `json:"hash,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	LastUsed  time.Time `json:"last_used,omitzero"`
}

// Tokens stores the MCP tokens, hashed (SHA-256: they are random), in
// <data-dir>/mcp.json.
type Tokens struct {
	path string

	mu       sync.Mutex
	list     []Token
	lastSave time.Time
}

// ErrNoToken is returned for an unknown token id.
var ErrNoToken = errors.New("unknown token")

// OpenTokens loads path if it exists.
func OpenTokens(path string) (*Tokens, error) {
	t := &Tokens{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	var st struct {
		Tokens []Token `json:"tokens"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	t.list = st.Tokens
	return t, nil
}

func hashToken(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func (t *Tokens) saveLocked() error {
	b, _ := json.MarshalIndent(map[string]any{"tokens": t.list}, "", "  ")
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return err
	}
	tmp := t.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	t.lastSave = time.Now()
	return os.Rename(tmp, t.path)
}

// Create makes a token and returns it with its secret, shown only once.
func (t *Tokens) Create(name string) (Token, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "AI assistant"
	}
	if len([]rune(name)) > 64 {
		name = string([]rune(name)[:64])
	}
	b := make([]byte, 32)
	rand.Read(b)
	secret := TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	id := make([]byte, 6)
	rand.Read(id)
	tok := Token{ID: hex.EncodeToString(id), Name: name, Hash: hashToken(secret), CreatedAt: time.Now().UTC()}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.list = append(t.list, tok)
	if err := t.saveLocked(); err != nil {
		t.list = t.list[:len(t.list)-1]
		return Token{}, "", err
	}
	tok.Hash = ""
	return tok, secret, nil
}

// List returns the tokens without their hashes.
func (t *Tokens) List() []Token {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Token, len(t.list))
	for i, tok := range t.list {
		tok.Hash = ""
		out[i] = tok
	}
	return out
}

// Revoke deletes a token.
func (t *Tokens) Revoke(id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, tok := range t.list {
		if tok.ID == id {
			t.list = append(t.list[:i:i], t.list[i+1:]...)
			return t.saveLocked()
		}
	}
	return ErrNoToken
}

// Check returns the token matching secret.
func (t *Tokens) Check(secret string) (Token, bool) {
	if !strings.HasPrefix(secret, TokenPrefix) {
		return Token{}, false
	}
	h := hashToken(secret)
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.list {
		if subtle.ConstantTimeCompare([]byte(t.list[i].Hash), []byte(h)) == 1 {
			t.list[i].LastUsed = time.Now().UTC()
			if time.Since(t.lastSave) > 10*time.Minute {
				_ = t.saveLocked()
			}
			tok := t.list[i]
			tok.Hash = ""
			return tok, true
		}
	}
	return Token{}, false
}
