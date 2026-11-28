package mdns

import "testing"

func TestSanitize(t *testing.T) {
	for in, want := range map[string]string{"gaming-pc.lan": "gaming-pc", "My PC_1": "My-PC-1", "": ""} {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
	if k := sortedKeys(map[string]string{"b": "", "a": "", "c": ""}); k[0] != "a" || k[2] != "c" {
		t.Errorf("keys = %v", k)
	}
}
