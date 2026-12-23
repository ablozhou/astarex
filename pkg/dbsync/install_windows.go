package dbsync

import "golang.org/x/sys/windows"

// MoveFileEx without MOVEFILE_REPLACE_EXISTING refuses a racing destination.
func installNew(source, target string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}
