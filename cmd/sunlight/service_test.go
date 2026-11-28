package main

import (
	"strings"
	"testing"
)

func TestSystemdUnit(t *testing.T) {
	u := systemdUnit("/opt/sun light/sunlight", []string{"--name", "Gaming PC", "--steam-launch-args", "-w {width} 100%"})
	for _, want := range []string{
		`ExecStart="/opt/sun light/sunlight" serve --name "Gaming PC" --steam-launch-args "-w {width} 100%%"`,
		"EnvironmentFile=-%h/.config/sunlight/sunlight.env",
		"WantedBy=default.target",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit misses %q:\n%s", want, u)
		}
	}
	if got := systemdQuote(`a"b\c`); got != `"a\"b\\c"` {
		t.Errorf("quote: %s", got)
	}
}

func TestWindowsTaskCommand(t *testing.T) {
	cmd, err := windowsTaskCommand(`C:\Tools\sunlight.exe`, []string{"--name", "Gaming PC"})
	if err != nil || cmd != `"C:\Tools\sunlight.exe" serve --hide-console --name "Gaming PC"` {
		t.Errorf("%q %v", cmd, err)
	}
	if _, err := windowsTaskCommand(`C:\sunlight.exe`, []string{strings.Repeat("x", 300)}); err == nil {
		t.Error("over-long task command accepted")
	}
}
