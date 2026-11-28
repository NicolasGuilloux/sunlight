package web

import (
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPasswordAndSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.json")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if a.HasPassword() {
		t.Fatal("fresh store has a password")
	}
	if _, err := a.Login("x", "1.2.3.4"); !errors.Is(err, ErrNoPassword) {
		t.Errorf("login without password: %v", err)
	}
	if err := a.SetPassword("short"); !errors.Is(err, ErrWeak) {
		t.Errorf("weak password: %v", err)
	}
	if err := a.SetPassword("correct horse"); err != nil {
		t.Fatal(err)
	}
	// Persisted, hashed.
	b, err := Open(path)
	if err != nil || !b.HasPassword() || !b.Matches("correct horse") || b.Matches("correct hors") {
		t.Fatalf("reopen: %v", err)
	}
	s, err := a.Login("correct horse", "1.2.3.4")
	if err != nil || s.Token == "" || s.CSRF == "" || s.Token == s.CSRF {
		t.Fatalf("login: %+v %v", s, err)
	}
	if got, ok := a.Session(s.Token); !ok || got.Addr != "1.2.3.4" {
		t.Errorf("session lookup: %+v %v", got, ok)
	}
	if !CheckCSRF(*s, s.CSRF) || CheckCSRF(*s, "") || CheckCSRF(*s, "nope") {
		t.Error("csrf check")
	}
	a.Logout(s.Token)
	if _, ok := a.Session(s.Token); ok {
		t.Error("session alive after logout")
	}
	// Changing the password ends sessions.
	s, _ = a.Login("correct horse", "1.2.3.4")
	a.SetPassword("battery staple")
	if _, ok := a.Session(s.Token); ok {
		t.Error("session alive after a password change")
	}
}

func TestIdleTimeoutAndLockout(t *testing.T) {
	a, _ := Open(filepath.Join(t.TempDir(), "web.json"))
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	a.SetPassword("correct horse")
	s, _ := a.Login("correct horse", "10.0.0.1")
	now = now.Add(8 * 24 * time.Hour)
	if _, ok := a.Session(s.Token); ok {
		t.Error("idle session still valid")
	}
	for i := 0; i < 5; i++ {
		if _, err := a.Login("wrong", "10.0.0.2"); !errors.Is(err, ErrBadPassword) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := a.Login("correct horse", "10.0.0.2"); !errors.Is(err, ErrLocked) {
		t.Errorf("locked address logged in: %v", err)
	}
	if _, err := a.Login("correct horse", "10.0.0.3"); err != nil {
		t.Errorf("other address locked too: %v", err)
	}
	now = now.Add(11 * time.Minute)
	if _, err := a.Login("correct horse", "10.0.0.2"); err != nil {
		t.Errorf("lock did not expire: %v", err)
	}
}

func TestGeneratePassword(t *testing.T) {
	p := GeneratePassword()
	if len(p) != 19 || strings.Count(p, "-") != 3 || p == GeneratePassword() {
		t.Errorf("generated %q", p)
	}
}

func TestStaticFiles(t *testing.T) {
	h := Static()
	for path, want := range map[string]string{"/": "<title>Sunlight</title>", "/assets/app.js": "function h(", "/assets/app.css": ".library"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}
