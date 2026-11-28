package session

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

// procRoot is /proc; tests point it to a fake tree.
var procRoot = "/proc"

// platformFinder follows Steam games through /proc. Steam starts every game
// under its "reaper" (`reaper SteamLaunch AppId=<appid> -- ...`), which stays
// alive until the whole game tree exits, and exports SteamAppId=<appid> to
// the game. A game process is the reaper, any of its descendants, or any
// process whose environment carries the app id (when it is readable, i.e.
// same user). This only sees processes of the same PID namespace: the runner
// must run next to Steam (it does, since Sunshine starts it).
type platformFinder struct{}

type procInfo struct {
	pid, ppid int
}

func (platformFinder) find(w provider.Watch) (bool, []int, error) {
	if w.Kind != provider.WatchSteam || w.SteamAppID == 0 {
		return false, nil, fmt.Errorf("unsupported watch %q", w.Kind)
	}
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return false, nil, err
	}
	appArg := []byte("AppId=" + strconv.FormatUint(uint64(w.SteamAppID), 10))
	envKeys := [][]byte{
		[]byte("SteamAppId=" + strconv.FormatUint(uint64(w.SteamAppID), 10)),
		[]byte("SteamGameId=" + strconv.FormatUint(uint64(w.SteamAppID), 10)),
	}
	self := os.Getpid()
	var procs []procInfo
	matched := map[int]bool{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		dir := filepath.Join(procRoot, e.Name())
		ppid := readPPID(filepath.Join(dir, "stat"))
		procs = append(procs, procInfo{pid, ppid})
		if cmd, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil && isReaper(cmd, appArg) {
			matched[pid] = true
			continue
		}
		if env, err := os.ReadFile(filepath.Join(dir, "environ")); err == nil {
			for _, kv := range bytes.Split(env, []byte{0}) {
				if bytes.Equal(kv, envKeys[0]) || bytes.Equal(kv, envKeys[1]) {
					matched[pid] = true
					break
				}
			}
		}
	}
	// Add descendants of matched processes.
	for changed := true; changed; {
		changed = false
		for _, p := range procs {
			if !matched[p.pid] && matched[p.ppid] {
				matched[p.pid] = true
				changed = true
			}
		}
	}
	pids := make([]int, 0, len(matched))
	for pid := range matched {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	return len(pids) > 0, pids, nil
}

func isReaper(cmdline, appArg []byte) bool {
	args := bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0})
	hasLaunch, hasApp := false, false
	for _, a := range args {
		if bytes.Equal(a, []byte("--")) {
			break // the game's own arguments follow
		}
		hasLaunch = hasLaunch || bytes.Equal(a, []byte("SteamLaunch"))
		hasApp = hasApp || bytes.Equal(a, appArg)
	}
	return hasLaunch && hasApp
}

// readPPID parses /proc/<pid>/stat: "pid (comm) state ppid ...". comm may
// contain spaces and parentheses, so parse after the last ')'.
func readPPID(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0
	}
	f := bytes.Fields(b[i+1:])
	if len(f) < 2 {
		return 0
	}
	ppid, _ := strconv.Atoi(string(f[1]))
	return ppid
}

// terminate signals the processes, children first so the reaper does not
// see them orphaned before they got the request.
func (platformFinder) terminate(pids []int, force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	for i := len(pids) - 1; i >= 0; i-- {
		syscall.Kill(pids[i], sig)
	}
}
