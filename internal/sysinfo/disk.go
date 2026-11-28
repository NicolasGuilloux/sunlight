// Package sysinfo exposes small OS-specific helpers.
package sysinfo

// DiskUsage describes the filesystem holding a path.
type DiskUsage struct {
	TotalBytes int64
	FreeBytes  int64 // available to the current user
}
