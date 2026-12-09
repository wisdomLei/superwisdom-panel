//go:build !windows && !linux

package deploy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
		case errors.Is(err, fs.ErrNotExist):
			return false, nil
		default:
			return false, err
		}
	}
	return false, nil
}

func secureDirectory(path string) error {
	return os.Chmod(path, 0o700)
}

func ensureSecureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return secureDirectory(path)
}

func atomicReplace(source, destination string) error {
	return os.Rename(source, destination)
}

func createDirectoryLink(target, link string) error {
	return os.Symlink(target, link)
}

func localAbsolutePathProblem(clean string, allowRoot bool) string {
	if !strings.HasPrefix(clean, "/") {
		return "must be an absolute POSIX path"
	}
	if !allowRoot && clean == "/" {
		return "must not be the filesystem root"
	}
	return ""
}

func makeEntrypointExecutable(string, Release) error {
	return nil
}

func applyServiceOwnership(string, string, string, bool, []string) error {
	return nil
}

func availableDiskBytes(path string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return stat.Bavail * uint64(stat.Bsize), nil
}
