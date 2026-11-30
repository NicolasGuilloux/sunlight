package sunshine

import (
	"os"
	"path/filepath"
	"testing"
)

// /proc/net tables as on steam-headless (host network), idle, then with a
// stream (video, control, audio UDP ports bound).
func TestPlatformSocketsLinux(t *testing.T) {
	dir := t.TempDir()
	orig := procNet
	procNet = dir
	t.Cleanup(func() { procNet = orig })
	head := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	os.WriteFile(filepath.Join(dir, "tcp"), []byte(head+
		"   0: 00000000:BB70 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 91832105 1 0000000000000000 100 0 0 10 0\n"+ // 47984 listen
		"   1: 00000000:BB75 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 91850640 1 0000000000000000 100 0 0 10 0\n"+ // 47989 listen
		"   2: 00000000:BB8A 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 91848108 1 0000000000000000 100 0 0 10 0\n"+ // 48010 listen
		"   3: 0402A8C0:BB70 0A02A8C0:D431 01 00000000:00000000 00:00000000 00000000  1000        0 91859999 1 0000000000000000 20 4 30 10 -1\n"), // 47984 established
		0o644)
	os.WriteFile(filepath.Join(dir, "udp"), []byte(head+
		"  10: 00000000:14E9 00000000:0000 07 00000000:00000000 00:00000000 00000000  1000        0 5353 2 0000000000000000 0\n"), 0o644)
	w := StreamWatch{ConfigDir: dir}
	if busy, why := streamingEN(w); busy {
		t.Fatalf("idle: %s", why)
	}
	os.WriteFile(filepath.Join(dir, "udp6"), []byte(head+
		"  20: 00000000000000000000000000000000:BB7E 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000  1000        0 91900001 2 0000000000000000 0\n"), 0o644) // 47998
	if busy, _ := streamingEN(w); !busy {
		t.Fatal("video socket on udp6 not seen")
	}
	tab, err := platformSockets()
	if err != nil || !tab.listen[48010] || !tab.established[47984] || tab.established[48010] || !tab.udp[47998] || !tab.udp[5353] {
		t.Errorf("table %+v %v", tab, err)
	}
}
