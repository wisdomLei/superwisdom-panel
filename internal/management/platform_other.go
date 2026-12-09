//go:build !windows && !linux

package management

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func entryIsReparsePoint(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func pathHasReparsePoint(path string) (bool, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	volume := filepath.VolumeName(absolute)
	current := volume + string(filepath.Separator)
	rest := strings.TrimPrefix(absolute, volume)
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		switch {
		case err == nil:
			if info.Mode()&os.ModeSymlink != 0 {
				return true, nil
			}
		case errors.Is(err, os.ErrNotExist):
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
	if !strings.HasPrefix(clean, "/") {
		return "must be an absolute POSIX path"
	}
	if !allowRoot && clean == "/" {
		return "must not be the filesystem root"
	}
	return ""
}

func isLogFileBusy(err error) bool {
	return errors.Is(err, fs.ErrPermission)
}

func secureDirectory(path string) error {
	return os.Chmod(path, 0o700)
}

func atomicReplace(source, destination string) error {
	return os.Rename(source, destination)
}

func ensureSecureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return secureDirectory(path)
}
