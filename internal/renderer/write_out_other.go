//go:build !darwin

package renderer

import "os"

func WriteOut(f *os.File) error { return f.Sync() }
