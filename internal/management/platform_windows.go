//go:build windows

package management

import (
	"errors"
	"os"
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

func quarantineRoot(directory string) string {
	volume := filepath.VolumeName(directory)
	if volume == "" {
		return ""
	}
	return filepath.Join(volume+string(filepath.Separator), "_superwisdom-retired")
}

func sameVolume(left, right string) bool {
	leftVolume := filepath.VolumeName(left)
	rightVolume := filepath.VolumeName(right)
	return leftVolume != "" && strings.EqualFold(leftVolume, rightVolume)
}

func localPathProblem(clean string, allowRoot bool) string {
	volume := filepath.VolumeName(clean)
	if volume == "" {
		return "must include a local volume"
	}
	if !allowRoot && (clean == volume || clean == volume+string(filepath.Separator)) {
		return "must not be a volume root"
	}
	return ""
}

func isLogFileBusy(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, os.ErrPermission)
}

func secureDirectory(path string) error {
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)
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

func ensureSecureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return secureDirectory(path)
}
