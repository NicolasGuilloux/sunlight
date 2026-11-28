package session

import (
	"os"
	"strconv"
	"strings"
)

// groupOnlyZombies reports whether every member of the process group pgid
// has exited and waits for its parent to reap it. Where nothing reaps
// orphans (a container without an init), killed games stay as zombies and
// would look alive forever.
func groupOnlyZombies(pgid int) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	members := 0
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		state, group, ok := procState(e.Name())
		if !ok || group != pgid {
			continue
		}
		if state != 'Z' && state != 'X' {
			return false
		}
		members++
	}
	return members > 0
}

// procState reads the state and process group of /proc/<pid>/stat. The
// command name is in parentheses and may contain spaces.
func procState(pid string) (state byte, pgrp int, ok bool) {
	b, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return 0, 0, false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, 0, false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 3 {
		return 0, 0, false
	}
	g, err := strconv.Atoi(f[2])
	if err != nil {
		return 0, 0, false
	}
	return f[0][0], g, true
}

// processGone reports whether pid has exited (zombies included).
func processGone(pid int) bool {
	state, _, ok := procState(strconv.Itoa(pid))
	return !ok || state == 'Z' || state == 'X'
}
