package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func renameDownload(root *os.Root, tmp, target string) error {
	err := root.Rename(tmp, target)
	if !errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		return err
	}

	// Some Windows sandboxes reject handle-relative rename. Pin each directory
	// without delete sharing and verify its identity before using a Win32 path.
	if !filepath.IsLocal(target) || filepath.Dir(tmp) != filepath.Dir(target) {
		return err
	}
	dir := root.Name()
	rel := "."
	for _, part := range append([]string{"."}, strings.Split(filepath.Dir(target), string(os.PathSeparator))...) {
		dir = filepath.Join(dir, part)
		rel = filepath.Join(rel, part)
		name, e := windows.UTF16PtrFromString(dir)
		if e != nil {
			return e
		}
		h, e := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if e != nil {
			return e
		}
		pin := os.NewFile(uintptr(h), dir)
		defer pin.Close()
		actual, e := pin.Stat()
		if e != nil {
			return e
		}
		expected, e := root.Stat(rel)
		if e != nil {
			return e
		}
		if !actual.IsDir() || !os.SameFile(actual, expected) {
			return err
		}
	}
	return os.Rename(filepath.Join(dir, filepath.Base(tmp)), filepath.Join(dir, filepath.Base(target)))
}
