//go:build !darwin

package renderer

import "os"

func writeOut(f *os.File) error { return f.Sync() }
