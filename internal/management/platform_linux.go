//go:build linux

package management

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
	current := string(filepath.Separator)
	rest := strings.TrimPrefix(absolute, current)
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

func localPathProblem(clean string, allowRoot bool) string {
	if !strings.HasPrefix(clean, "/") {
		return "must be an absolute POSIX path"
	}
	if !allowRoot && clean == "/" {
		return "must not be the filesystem root"
	}
	return ""
}

// isLogFileBusy reports a log file that is still open. Linux reports EBUSY for
// a file that is mapped or has an active lease; EACCES may mean the file was
// created by another account.
func isLogFileBusy(err error) bool {
	return errors.Is(err, syscall.EBUSY) || errors.Is(err, fs.ErrPermission)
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
