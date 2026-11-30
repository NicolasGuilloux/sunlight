package provider

import "testing"

func TestPlatformName(t *testing.T) {
	for in, want := range map[string]string{"switch": "Nintendo Switch", "Switch2": "Nintendo Switch 2", "arcade": "Arcade", "": ""} {
		if got := PlatformName(in); got != want {
			t.Errorf("PlatformName(%q) = %q, want %q", in, got, want)
		}
	}
}
