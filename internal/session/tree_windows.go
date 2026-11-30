package session

import (
	"sort"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processTree lists root and its descendants.
func processTree(root int) []int {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return []int{root}
	}
	defer windows.CloseHandle(snap)
	type proc struct{ pid, ppid int }
	var procs []proc
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		procs = append(procs, proc{int(e.ProcessID), int(e.ParentProcessID)})
	}
	matched := map[int]bool{root: true}
	for changed := true; changed; {
		changed = false
		for _, p := range procs {
			// Windows reuses pids and keeps stale parent ids: a process
			// cannot be its own ancestor.
			if !matched[p.pid] && matched[p.ppid] && p.pid != p.ppid {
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
