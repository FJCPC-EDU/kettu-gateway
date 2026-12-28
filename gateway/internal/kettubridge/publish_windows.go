package kettubridge

import "golang.org/x/sys/windows"

// Both names are in the same directory. Zero flags forbid both replacement
// and a copy fallback, without requiring hard links (not available on exFAT).
func publishNew(tmp, path string) error {
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}
