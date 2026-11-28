package cache

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDir(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	d := &Dir{Path: t.TempDir(), Now: func() time.Time { return now }}
	type v struct{ A string }
	if err := d.Put("sgdb/steam/570", v{"x"}); err != nil {
		t.Fatal(err)
	}
	var got v
	if _, ok := d.Get("sgdb/steam/570", time.Hour, &got); !ok || got.A != "x" {
		t.Fatalf("got %+v %v", got, ok)
	}
	now = now.Add(2 * time.Hour)
	if _, ok := d.Get("sgdb/steam/570", time.Hour, &got); ok {
		t.Fatal("expired entry returned")
	}
	if _, ok := d.Get("sgdb/steam/570", 0, &got); !ok {
		t.Fatal("maxAge 0 should ignore age")
	}
	if _, ok := d.Get("missing", 0, &got); ok {
		t.Fatal("missing key found")
	}
}

func TestDirKeysStayInside(t *testing.T) {
	d := &Dir{Path: t.TempDir()}
	for _, k := range []string{"../../etc/passwd", "a/../../b", "/abs", "x/./y", "name with spaces/é"} {
		f := d.file(k)
		rel, err := filepath.Rel(d.Path, f)
		if err != nil || strings.HasPrefix(rel, "..") {
			t.Errorf("key %q escapes: %s", k, f)
		}
	}
}

func TestNilDir(t *testing.T) {
	var d *Dir
	var x int
	if _, ok := d.Get("a", 0, &x); ok {
		t.Fatal("nil cache hit")
	}
	if d.Put("a", 1) == nil {
		t.Fatal("nil cache put should fail")
	}
}
