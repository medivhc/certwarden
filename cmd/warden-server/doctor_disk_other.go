//go:build !linux

package main

import "errors"

func freeDisk(string) (uint64, error) {
	return 0, errors.New("disk space check is only implemented on linux")
}
