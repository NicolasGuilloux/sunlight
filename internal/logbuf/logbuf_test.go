package logbuf

import (
	"reflect"
	"testing"
)

func TestRing(t *testing.T) {
	r := &Ring{Size: 3}
	if got := r.Lines(); len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
	r.Write([]byte("a\nb\n"))
	r.Write([]byte("c"))
	if got := r.Lines(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("partial line kept back: %v", got)
	}
	r.Write([]byte("\nd\ne\n"))
	if got := r.Lines(); !reflect.DeepEqual(got, []string{"c", "d", "e"}) {
		t.Fatalf("wrapped: %v", got)
	}
}
