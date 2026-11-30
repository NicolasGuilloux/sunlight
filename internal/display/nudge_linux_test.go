package display

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func fakeInput(t *testing.T, devs map[string][2]string) {
	t.Helper()
	sys, dev := t.TempDir(), t.TempDir()
	for ev, d := range devs {
		dir := filepath.Join(sys, ev, "device", "capabilities")
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(sys, ev, "device", "name"), []byte(d[0]+"\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "rel"), []byte(d[1]+"\n"), 0o644)
		os.WriteFile(filepath.Join(dev, ev), nil, 0o644)
	}
	origSys, origDev := sysInput, devInput
	sysInput, devInput = sys, dev
	t.Cleanup(func() { sysInput, devInput = origSys, origDev })
}

func TestPointerDevice(t *testing.T) {
	fakeInput(t, map[string][2]string{
		"event23": {"libvirtualhid Keyboard", "0"},
		"event24": {"libvirtualhid Mouse", "1943"},
		"event25": {"Some Touchpad", "3"},
		"event26": {"Wheel only", "140"},
	})
	if got := pointerDevice(); got != filepath.Join(devInput, "event24") {
		t.Errorf("device %q, want the mouse", got)
	}
	fakeInput(t, map[string][2]string{"event3": {"Power Button", "0"}})
	if got := pointerDevice(); got != "" {
		t.Errorf("device %q, want none", got)
	}
}

// The nudge is REL_X +1, SYN, REL_X -1, SYN: net zero, no button.
func TestNudgePointer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "event24")
	os.WriteFile(path, nil, 0o644)
	if err := nudgePointer(path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	var evs []inputEvent
	r := bytes.NewReader(b)
	for r.Len() > 0 {
		var ev inputEvent
		if err := binary.Read(r, binary.NativeEndian, &ev); err != nil {
			t.Fatal(err)
		}
		evs = append(evs, ev)
	}
	want := []inputEvent{{Type: evRel, Code: relX, Value: 1}, {Type: evSyn}, {Type: evRel, Code: relX, Value: -1}, {Type: evSyn}}
	if len(evs) != len(want) {
		t.Fatalf("events %+v", evs)
	}
	sum := int32(0)
	for i, ev := range evs {
		if ev.Type != want[i].Type || ev.Code != want[i].Code || ev.Value != want[i].Value {
			t.Errorf("event %d %+v, want %+v", i, ev, want[i])
		}
		sum += ev.Value
	}
	if sum != 0 {
		t.Errorf("net motion %d", sum)
	}
}
