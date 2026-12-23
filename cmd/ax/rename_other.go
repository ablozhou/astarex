//go:build !windows

package main

import "os"

func renameDownload(root *os.Root, tmp, target string) error {
	return root.Rename(tmp, target)
}
