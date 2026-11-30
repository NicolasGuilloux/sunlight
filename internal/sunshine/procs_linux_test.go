package sunshine

import (
	"os"
	"path/filepath"
	"testing"
)

// A fake /proc: Sunshine (pid 100) listens on 47989 and runs `sunlight
// launch` (pid 200); pid 300 belongs to someone else.
func TestSunshineChildren(t *testing.T) {
	root := t.TempDir()
	net := filepath.Join(root, "net")
	os.MkdirAll(net, 0o755)
	os.WriteFile(filepath.Join(net, "tcp"), []byte(
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"+
			"   0: 00000000:BB75 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 5555 1 0000000000000000 100 0 0 10 0\n"+
			"   1: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 7777 1 0000000000000000 100 0 0 10 0\n"), 0o644)
	proc := func(pid, ppid, comm, cmd string, sockets ...string) {
		d := filepath.Join(root, pid)
		os.MkdirAll(filepath.Join(d, "fd"), 0o755)
		os.WriteFile(filepath.Join(d, "stat"), []byte(pid+" ("+comm+") S "+ppid+" 1 1 0 -1\n"), 0o644)
		os.WriteFile(filepath.Join(d, "cmdline"), []byte(cmd), 0o644)
		for i, s := range sockets {
			os.Symlink("socket:["+s+"]", filepath.Join(d, "fd", string(rune('3'+i))))
		}
	}
	proc("100", "1", "sunshine (nvenc)", "sunshine\x00sunshine.conf\x00", "5555")
	proc("200", "100", "sunlight", "/home/u/.local/bin/sunlight\x00launch\x00")
	proc("300", "1", "steam", "steam\x00", "7777")
	origNet, origRoot := procNet, procRoot
	procNet, procRoot = net, root
	t.Cleanup(func() { procNet, procRoot = origNet, origRoot; sunshinePID.pid = 0 })

	apps, err := sunshineChildren(47989)
	if err != nil || len(apps) != 1 || apps[0] != "/home/u/.local/bin/sunlight launch" {
		t.Fatalf("apps %q %v", apps, err)
	}
	os.RemoveAll(filepath.Join(root, "200"))
	if apps, err := sunshineChildren(47989); err != nil || len(apps) != 0 {
		t.Errorf("idle: %q %v", apps, err)
	}
	// Nobody listens: Sunshine is down, no apps and no error.
	if apps, err := sunshineChildren(47000); err != nil || apps != nil {
		t.Errorf("down: %q %v", apps, err)
	}
	// The listener's owner is not visible.
	os.RemoveAll(filepath.Join(root, "100"))
	sunshinePID.pid = 0
	if _, err := sunshineChildren(47989); err == nil {
		t.Error("hidden owner accepted")
	}
}
