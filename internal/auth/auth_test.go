package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newManager(t *testing.T) (*Manager, string, *time.Time) {
	path := filepath.Join(t.TempDir(), "state.json")
	m, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	return m, path, &now
}

func TestPairingFlow(t *testing.T) {
	m, path, _ := newManager(t)
	req, err := m.StartPairing("Nover's iPhone", "1234", "192.168.1.20")
	if err != nil {
		t.Fatal(err)
	}
	if approved, _, _, err := m.PairStatus(req.ID); approved || err != nil {
		t.Fatalf("status before approval: %v %v", approved, err)
	}
	if p := m.Pending(); len(p) != 1 || p[0].Name != "Nover's iPhone" {
		t.Fatalf("pending = %+v", p)
	}
	if _, err := m.Approve("9999", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("wrong pin: %v", err)
	}
	c, err := m.Approve("1234", "")
	if err != nil {
		t.Fatal(err)
	}
	approved, token, clientID, err := m.PairStatus(req.ID)
	if !approved || err != nil || len(token) != 64 || clientID != c.ID {
		t.Fatalf("status after approval: %v %q %q %v", approved, token, clientID, err)
	}
	// Token delivered once.
	if _, _, _, err := m.PairStatus(req.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second status: %v", err)
	}
	if got, ok := m.Authenticate(token); !ok || got.ID != c.ID {
		t.Error("token rejected")
	}
	if _, ok := m.Authenticate(token + "x"); ok {
		t.Error("wrong token accepted")
	}

	// Persisted, without the plain token, and reloadable.
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), token) {
		t.Error("plain token written to disk")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("state file mode %v", fi.Mode().Perm())
	}
	m2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m2.Authenticate(token); !ok || m2.ServerID() != m.ServerID() {
		t.Error("state not reloaded")
	}
	if err := m2.Revoke(c.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := m2.Authenticate(token); ok {
		t.Error("revoked token accepted")
	}
}

func TestPairingValidationAndLimits(t *testing.T) {
	m, _, now := newManager(t)
	for _, pin := range []string{"", "123", "123456789", "12a4"} {
		if _, err := m.StartPairing("x", pin, ""); !errors.Is(err, ErrInvalidPIN) {
			t.Errorf("pin %q: %v", pin, err)
		}
	}
	for _, name := range []string{"", "   ", strings.Repeat("a", 65), "bad\nname"} {
		if _, err := m.StartPairing(name, "1234", ""); !errors.Is(err, ErrInvalidName) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	for i := 0; i < 5; i++ {
		if _, err := m.StartPairing("dev", "1111", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.StartPairing("dev", "1111", ""); !errors.Is(err, ErrTooManyPending) {
		t.Errorf("limit: %v", err)
	}
	if _, err := m.Approve("1111", ""); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("ambiguous: %v", err)
	}
	p := m.Pending()
	if _, err := m.Approve("1111", p[2].ID); err != nil {
		t.Errorf("approve by id: %v", err)
	}
	if err := m.Deny(p[0].ID); err != nil {
		t.Error(err)
	}
	// Requests expire.
	*now = now.Add(6 * time.Minute)
	if len(m.Pending()) != 0 {
		t.Error("requests did not expire")
	}
	if _, err := m.StartPairing("dev", "1111", ""); err != nil {
		t.Errorf("after expiry: %v", err)
	}
}

func TestPairStatusReasons(t *testing.T) {
	m, _, now := newManager(t)
	denied, _ := m.StartPairing("a", "1111", "")
	expired, _ := m.StartPairing("b", "2222", "")
	if err := m.Deny(denied.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := m.PairStatus(denied.ID); !errors.Is(err, ErrPairDenied) {
		t.Errorf("denied: %v", err)
	}
	*now = now.Add(6 * time.Minute)
	if _, _, _, err := m.PairStatus(expired.ID); !errors.Is(err, ErrPairExpired) {
		t.Errorf("expired: %v", err)
	}
	if _, _, _, err := m.PairStatus("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	// Forgotten after an hour.
	*now = now.Add(2 * time.Hour)
	if _, _, _, err := m.PairStatus(denied.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("denied, much later: %v", err)
	}
}

func TestOnRevoke(t *testing.T) {
	m, _, _ := newManager(t)
	req, _ := m.StartPairing("a", "1111", "")
	c, err := m.Approve("1111", req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	m.OnRevoke(func(id string) { got = append(got, id) })
	if err := m.Revoke("missing"); !errors.Is(err, ErrNotFound) || len(got) != 0 {
		t.Errorf("revoke unknown: %v %v", err, got)
	}
	if err := m.Revoke(c.ID); err != nil || len(got) != 1 || got[0] != c.ID {
		t.Errorf("revoke: %v %v", err, got)
	}
}

func TestCancelPairing(t *testing.T) {
	m, _, _ := newManager(t)
	req, _ := m.StartPairing("a", "1111", "")
	if err := m.Cancel(req.ID); err != nil {
		t.Fatal(err)
	}
	if len(m.Pending()) != 0 {
		t.Error("cancelled request still pending")
	}
	if err := m.Cancel(req.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second cancel: %v", err)
	}
	if _, err := m.Approve("1111", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("approve a cancelled request: %v", err)
	}
	approved, _ := m.StartPairing("b", "2222", "")
	m.Approve("2222", "")
	if err := m.Cancel(approved.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancel an approved request: %v", err)
	}
}
