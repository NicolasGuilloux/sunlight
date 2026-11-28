package tlscert

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreate(t *testing.T) {
	dir := t.TempDir()
	c1, err := LoadOrCreate(dir, "gamingpc")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := LoadOrCreate(dir, "gamingpc")
	if err != nil {
		t.Fatal(err)
	}
	if Fingerprint(c1) != Fingerprint(c2) || len(Fingerprint(c1)) != 64 {
		t.Error("certificate not reused")
	}
	leaf, err := x509.ParseCertificate(c1.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Subject.CommonName != "Sunlight gamingpc" || leaf.NotAfter.Sub(leaf.NotBefore).Hours() < 24*365*19 {
		t.Errorf("leaf = %v %v-%v", leaf.Subject, leaf.NotBefore, leaf.NotAfter)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "key.pem")); fi.Mode().Perm() != 0o600 {
		t.Errorf("key mode %v", fi.Mode().Perm())
	}
}
