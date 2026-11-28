// Package sysinfo exposes small OS-specific helpers.
package sysinfo

// DiskUsage describes the filesystem holding a path.
type DiskUsage struct {
	TotalBytes int64
	FreeBytes  int64 // available to the current user
	// ID identifies the filesystem (device number, or the Windows volume),
	// so paths on the same disk can be counted once.
	ID string
}
