package sunshine

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// procRoot is /proc; tests point it to a fake tree.
var procRoot = "/proc"

var sunshinePID struct {
	sync.Mutex
	pid int
}

// sunshineChildren lists the processes started by the process listening on
// Sunshine's HTTP port (the apps Sunshine runs: `sunlight launch`, an
// emulator...). No listener: Sunshine is down, no apps.
func sunshineChildren(port int) ([]string, error) {
	inodes := listenInodes(port)
	if len(inodes) == 0 {
		return nil, nil
	}
	pid := ownerPID(inodes)
	if pid == 0 {
		return nil, fmt.Errorf("the process listening on port %d is not visible (another user?)", port)
	}
	var out []string
	entries, _ := os.ReadDir(procRoot)
	for _, e := range entries {
		child, err := strconv.Atoi(e.Name())
		if err != nil || child == pid {
			continue
		}
		if ppid(child) == pid {
			out = append(out, cmdline(child))
		}
	}
	return out, nil
}

// listenInodes returns the socket inodes of the TCP listeners on port.
func listenInodes(port int) map[string]bool {
	out := map[string]bool{}
	for _, name := range []string{"tcp", "tcp6"} {
		f, err := os.Open(filepath.Join(procNet, name))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Scan()
		for sc.Scan() {
			// sl local rem st tx:rx tr:when retrnsmt uid timeout inode
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			i := strings.LastIndexByte(fields[1], ':')
			if p, err := strconv.ParseUint(fields[1][i+1:], 16, 16); err == nil && int(p) == port && fields[9] != "0" {
				out[fields[9]] = true
			}
		}
		f.Close()
	}
	return out
}

// ownerPID finds the process holding one of the sockets (the last one
// found is tried first).
func ownerPID(inodes map[string]bool) int {
	sunshinePID.Lock()
	defer sunshinePID.Unlock()
	if p := sunshinePID.pid; p != 0 && holds(p, inodes) {
		return p
	}
	sunshinePID.pid = 0
	entries, _ := os.ReadDir(procRoot)
	for _, e := range entries {
		p, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if holds(p, inodes) {
			sunshinePID.pid = p
			return p
		}
	}
	return 0
}

func holds(pid int, inodes map[string]bool) bool {
	dir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
	fds, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, fd := range fds {
		l, err := os.Readlink(filepath.Join(dir, fd.Name()))
		if err != nil {
			continue
		}
		if in, ok := strings.CutPrefix(l, "socket:["); ok && inodes[strings.TrimSuffix(in, "]")] {
			return true
		}
	}
	return false
}

// ppid reads the parent of pid from /proc/pid/stat (0 when unknown).
func ppid(pid int) int {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0
	}
	// pid (comm) state ppid ...; comm may hold spaces and parentheses.
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0
	}
	p, _ := strconv.Atoi(f[1])
	return p
}

func cmdline(pid int) string {
	b, _ := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cmdline"))
	s := strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", " "))
	if s == "" {
		s = "pid " + strconv.Itoa(pid)
	}
	if len(s) > 100 {
		s = s[:100]
	}
	return s
}
