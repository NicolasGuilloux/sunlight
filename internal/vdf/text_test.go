package vdf

import (
	"os"
	"strings"
	"testing"
)

func mustParseFile(t *testing.T, name string) *Node {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n, err := Parse(f)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return n
}

func TestParseLibraryFolders(t *testing.T) {
	root := mustParseFile(t, "libraryfolders.vdf")
	lf := root.Child("LibraryFolders") // case-insensitive
	if lf == nil || !lf.IsObject() {
		t.Fatal("libraryfolders section not found")
	}
	if got := len(lf.Children); got != 2 {
		t.Fatalf("got %d libraries, want 2", got)
	}
	if p := lf.String("1", "path"); p != "/mnt/games/SteamLibrary" {
		t.Errorf("path = %q", p)
	}
	if l := lf.String("1", "label"); l != "Games SSD" {
		t.Errorf("label = %q", l)
	}
	if sz := lf.Int64("1", "apps", "570"); sz != 39811234567 {
		t.Errorf("apps/570 = %d", sz)
	}
	if ts := lf.Int64("1", "totalsize"); ts != 1000203837440 {
		t.Errorf("totalsize = %d", ts)
	}
}

func TestParseEdgeCases(t *testing.T) {
	root := mustParseFile(t, "edge.vdf")
	r := root.Child("root")
	tests := map[string]string{
		"Path":              `C:\Program Files (x86)\Steam`,
		"Quote":             `say "hi"`,
		"Tabbed":            "a\tb",
		"unquoted_key":      "unquoted_value",
		"Raw":               `D:\Games\Steam`,
		"dup":               "1",
		"cond":              "win",
		"nested/deep/value": "42",
	}
	for path, want := range tests {
		if got := r.String(strings.Split(path, "/")...); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	var dups int
	for _, c := range r.Children {
		if c.Key == "dup" {
			dups++
		}
	}
	if dups != 2 {
		t.Errorf("duplicate keys kept = %d, want 2", dups)
	}
	if e := r.Child("empty"); e == nil || !e.IsObject() || len(e.Children) != 0 {
		t.Errorf("empty section not parsed as object: %+v", e)
	}
	if r.Get("missing", "path") != nil || r.String("missing") != "" || r.Int64("Path") != 0 {
		t.Error("missing lookups should return zero values")
	}
}

func TestParseErrors(t *testing.T) {
	for name, src := range map[string]string{
		"unclosed section": `"a" { "b" "c"`,
		"unterminated":     `"a" "b`,
		"stray close":      `"a" "b" }`,
		"missing value":    `"a" { "b" }`,
		"open as key":      `{ }`,
	} {
		if _, err := ParseString(src); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestParseBOMAndCRLF(t *testing.T) {
	src := "\xef\xbb\xbf\"AppState\"\r\n{\r\n\t\"appid\"\t\t\"570\"\r\n}\r\n"
	n, err := ParseString(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := n.Int64("AppState", "appid"); got != 570 {
		t.Errorf("appid = %d", got)
	}
}

func TestMarshalRoundTrip(t *testing.T) {
	root := mustParseFile(t, "edge.vdf")
	again, err := ParseBytes(Marshal(root))
	if err != nil {
		t.Fatalf("re-parse: %v\n%s", err, Marshal(root))
	}
	for _, path := range [][]string{{"Root", "Path"}, {"Root", "Quote"}, {"Root", "Tabbed"}, {"Root", "Nested", "deep", "value"}} {
		if a, b := root.String(path...), again.String(path...); a != b {
			t.Errorf("%v: %q != %q", path, a, b)
		}
	}
}
