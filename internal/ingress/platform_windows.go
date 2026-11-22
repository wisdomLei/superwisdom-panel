//go:build windows

package ingress

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func entryIsReparsePoint(path string) bool {
	attributes, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(path))
	return err == nil && attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func pathHasReparsePoint(path string) (bool, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	volume := filepath.VolumeName(absolute)
	if volume == "" {
		return false, errors.New("path has no local volume")
	}
	current := volume + string(filepath.Separator)
	rest := strings.TrimPrefix(absolute, volume)
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		attributes, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(current))
		switch {
		case err == nil:
			if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
				return true, nil
			}
		case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
			return false, nil
		default:
			return false, err
		}
	}
	return false, nil
}

func atomicReplace(source, destination string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
