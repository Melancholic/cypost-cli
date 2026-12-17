//go:build !linux && !windows && !darwin && !freebsd && !netbsd && !openbsd

package main

import "os"

// Elsewhere cypost never asks: --accept-declarations is needed.
func isTerminal(*os.File) bool { return false }
