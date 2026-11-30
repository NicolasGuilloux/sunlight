//go:build !linux && !windows

package session

// processTree: only the root process is known here.
func processTree(root int) []int { return []int{root} }
