//go:build linux

package main

import (
	"fmt"
	"syscall"
)

// freeDisk returns the bytes available to unprivileged users on the filesystem
// that hosts path.
func freeDisk(path string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	if stat.Bsize <= 0 {
		return 0, fmt.Errorf("statfs %s: invalid block size %d", path, stat.Bsize)
	}
	return stat.Bavail * uint64(stat.Bsize), nil
}
