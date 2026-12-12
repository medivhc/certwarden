//go:build windows

package main

import "os"

// Windows delivers Ctrl+C as os.Interrupt. Service stop/shutdown is handled
// by the svc handler, so there is no SIGTERM equivalent to wait for here.
func shutdownSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
