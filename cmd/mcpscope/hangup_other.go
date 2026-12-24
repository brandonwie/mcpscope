//go:build !darwin && !linux

package main

import "syscall"

// waitForHangup is not there for this system. A write still notices that the reader is gone.
func waitForHangup(int) error { return syscall.ENOSYS }
