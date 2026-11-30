package display

import (
	"strconv"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestKWinReceiver(t *testing.T) {
	k := &kwinWatch{kwin: ":1.5", first: make(chan struct{})}
	r := kwinReceiver{k}
	if snaps := k.take(); snaps != nil {
		t.Fatalf("before any update: %v", snaps)
	}
	if err := r.Update(":1.9", `{"windows":[]}`); err == nil {
		t.Error("an update from another bus client was accepted")
	}
	if err := r.Update(":1.5", `not json`); err == nil {
		t.Error("bad JSON accepted")
	}
	for i := 1; i <= 3; i++ {
		if err := r.Update(dbus.Sender(":1.5"), `{"screen_w":`+strconv.Itoa(i)+`,"windows":[]}`); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-k.first:
	default:
		t.Error("first snapshot not signalled")
	}
	snaps := k.take()
	if len(snaps) != 3 || snaps[0].ScreenW != 1 || snaps[2].ScreenW != 3 || snaps[2].Time.IsZero() {
		t.Fatalf("take: %+v", snaps)
	}
	// Nothing new: the current snapshot again.
	if snaps := k.take(); len(snaps) != 1 || snaps[0].ScreenW != 3 {
		t.Fatalf("take without updates: %+v", snaps)
	}
	for i := 0; i < kwinPendingMax+10; i++ {
		r.Update(":1.5", `{"windows":[]}`)
	}
	if n := len(k.take()); n != kwinPendingMax {
		t.Errorf("pending not bounded: %d", n)
	}
}
