//go:build unix

package sysinfo

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// Disk returns the size and free space of the filesystem holding path.
func Disk(path string) (DiskUsage, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return DiskUsage{}, err
	}
	bs := int64(st.Bsize) //nolint:unconvert // type differs per OS
	d := DiskUsage{TotalBytes: int64(st.Blocks) * bs, FreeBytes: int64(st.Bavail) * bs}
	var fi unix.Stat_t
	if unix.Stat(path, &fi) == nil {
		d.ID = strconv.FormatUint(uint64(fi.Dev), 10) //nolint:unconvert // type differs per OS
	}
	return d, nil
}
