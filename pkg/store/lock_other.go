//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package store

import "os"

func tryLock(*os.File) (bool, error) { return false, os.ErrInvalid }
