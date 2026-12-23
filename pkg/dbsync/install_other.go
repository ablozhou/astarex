//go:build !windows

package dbsync

import "os"

// Publish without replacing an existing path.
func installNew(source, target string) error { return os.Link(source, target) }
