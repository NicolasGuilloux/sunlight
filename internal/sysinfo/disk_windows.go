package sysinfo

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Disk returns the size and free space of the volume holding path.
func Disk(path string) (DiskUsage, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return DiskUsage{}, err
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return DiskUsage{}, err
	}
	id := path
	if abs, err := filepath.Abs(path); err == nil {
		id = abs
	}
	return DiskUsage{TotalBytes: int64(total), FreeBytes: int64(free), ID: strings.ToUpper(filepath.VolumeName(id))}, nil
}
