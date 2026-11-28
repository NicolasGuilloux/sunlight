//go:build unix

package sysinfo

import "golang.org/x/sys/unix"

// Disk returns the size and free space of the filesystem holding path.
func Disk(path string) (DiskUsage, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return DiskUsage{}, err
	}
	bs := int64(st.Bsize) //nolint:unconvert // type differs per OS
	return DiskUsage{TotalBytes: int64(st.Blocks) * bs, FreeBytes: int64(st.Bavail) * bs}, nil
}
