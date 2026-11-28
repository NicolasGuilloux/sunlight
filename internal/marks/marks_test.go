package marks

import (
	"path/filepath"
	"testing"
)

func TestMarks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "marks.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if f, h := s.Marks("steam", "570"); f != nil || h != nil {
		t.Errorf("unset marks: %v %v", f, h)
	}
	yes, no := true, false
	if err := s.Set("steam", "570", &yes, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("steam", "570", nil, &no); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	f, h := s.Marks("steam", "570")
	if f == nil || !*f || h == nil || *h {
		t.Errorf("after reopen: %v %v", f, h)
	}
}
