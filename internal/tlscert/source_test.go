package tlscert

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writePair writes a certificate and key like Sunshine's credentials/ dir
// and returns the certificate's SHA-256.
func writePair(t *testing.T, dir, name string) string {
	t.Helper()
	certPEM, keyPEM, err := Generate(name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(dir, 0o700)
	if err := os.WriteFile(filepath.Join(dir, "cacert.pem"), certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cakey.pem"), keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode(certPEM)
	sum := sha256.Sum256(b.Bytes)
	return hex.EncodeToString(sum[:])
}

func ownCert(t *testing.T) func() (tls.Certificate, error) {
	dir := t.TempDir()
	return func() (tls.Certificate, error) { return LoadOrCreate(dir, "pc") }
}

func TestSourceModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	sunFP := writePair(t, dir, "Sunshine Gamestream Host")
	cert, key := filepath.Join(dir, "cacert.pem"), filepath.Join(dir, "cakey.pem")

	s, err := NewSource(SunshineAuto, cert, key, ownCert(t), nil)
	if err != nil || s.Kind() != KindSunshine || s.Fingerprint() != sunFP {
		t.Fatalf("auto, readable: %v %s %s", err, s.Kind(), s.Fingerprint())
	}
	if c, _ := s.GetCertificate(nil); Fingerprint(*c) != sunFP {
		t.Fatal("GetCertificate does not serve Sunshine's certificate")
	}
	s, err = NewSource(SunshineOff, cert, key, ownCert(t), nil)
	if err != nil || s.Kind() != KindSunlight || s.Fingerprint() == sunFP {
		t.Fatalf("off: %v %s", err, s.Kind())
	}

	// Key unreadable (missing here): auto falls back, on fails.
	missing := filepath.Join(dir, "nope.pem")
	s, err = NewSource(SunshineAuto, cert, missing, ownCert(t), nil)
	if err != nil || s.Kind() != KindSunlight || s.Fingerprint() == "" {
		t.Fatalf("auto, unreadable: %v %+v", err, s)
	}
	if _, err := NewSource(SunshineOn, cert, missing, ownCert(t), nil); err == nil {
		t.Fatal("on with an unreadable key must fail")
	}
	if _, err := NewSource(SunshineAuto, "", "", ownCert(t), nil); err != nil {
		t.Fatalf("auto without Sunshine: %v", err)
	}
	if _, err := NewSource("maybe", cert, key, ownCert(t), nil); err == nil {
		t.Fatal("bad mode accepted")
	}
}

func TestSourceReload(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	first := writePair(t, dir, "one")
	cert, key := filepath.Join(dir, "cacert.pem"), filepath.Join(dir, "cakey.pem")
	s, err := NewSource(SunshineOn, cert, key, ownCert(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	s.OnChange(func(fp, kind string) { got = append(got, fp+"/"+kind) })
	s.Reload() // unchanged files: nothing happens
	if len(got) != 0 {
		t.Fatalf("reload without change: %v", got)
	}

	// Sunshine regenerated its credentials.
	time.Sleep(10 * time.Millisecond)
	second := writePair(t, dir, "two")
	s.Reload()
	if s.Fingerprint() != second || second == first || len(got) != 1 || got[0] != second+"/sunshine" {
		t.Fatalf("after regeneration: fp=%s got=%v", s.Fingerprint(), got)
	}

	// Files gone: the last certificate stays served.
	os.Remove(key)
	s.Reload()
	if s.Fingerprint() != second || s.Kind() != KindSunshine {
		t.Fatal("certificate dropped when Sunshine's files became unreadable")
	}
}

func TestSourceAutoSwitchesWhenReadable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	cert, key := filepath.Join(dir, "cacert.pem"), filepath.Join(dir, "cakey.pem")
	s, err := NewSource(SunshineAuto, cert, key, ownCert(t), nil)
	if err != nil || s.Kind() != KindSunlight {
		t.Fatalf("start: %v %s", err, s.Kind())
	}
	fp := writePair(t, dir, "later")
	s.Reload()
	if s.Kind() != KindSunshine || s.Fingerprint() != fp {
		t.Fatalf("after Sunshine created its files: %s %s", s.Kind(), s.Fingerprint())
	}
}
