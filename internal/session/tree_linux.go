package session

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

// processTree lists root and the processes it started: its descendants,
// and the members of its process group (a game runs in its own group, see
// ownGroup; a child that daemonized keeps the group but loses the parent).
func processTree(root int) []int {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return []int{root}
	}
	type proc struct{ pid, ppid int }
	var procs []proc
	matched := map[int]bool{root: true}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		ppid, pgrp, ok := readStat(filepath.Join(procRoot, e.Name(), "stat"))
		if !ok {
			continue
		}
		procs = append(procs, proc{pid, ppid})
		if pgrp == root {
			matched[pid] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, p := range procs {
			if !matched[p.pid] && matched[p.ppid] {
				matched[p.pid] = true
				changed = true
			}
		}
	}
	out := make([]int, 0, len(matched))
	for pid := range matched {
		out = append(out, pid)
	}
	sort.Ints(out)
	return out
}

// readStat parses the parent and process group of /proc/<pid>/stat
// ("pid (comm) state ppid pgrp ..."; comm may hold spaces and parentheses).
func readStat(path string) (ppid, pgrp int, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, 0, false
	}
	f := bytes.Fields(b[i+1:])
	if len(f) < 3 {
		return 0, 0, false
	}
	ppid, err1 := strconv.Atoi(string(f[1]))
	pgrp, err2 := strconv.Atoi(string(f[2]))
	return ppid, pgrp, err1 == nil && err2 == nil
}
