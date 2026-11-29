//go:build !windows

package steam

import (
	"io/fs"
	"path/filepath"
	"syscall"
)

// dirAllocation sums the apparent size and the allocated bytes of the files
// under dir. ok is false when the platform does not report allocation.
func dirAllocation(dir string) (apparent, allocated int64, ok bool) {
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		apparent += fi.Size()
		if st, isSys := fi.Sys().(*syscall.Stat_t); isSys {
			allocated += int64(st.Blocks) * 512
			ok = true
		}
		return nil
	})
	return apparent, allocated, ok
}
