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

// linuxQuarantineRoot sits on the same filesystem as /opt and /var in the
// default layout, so a project directory can always be renamed into it.
const linuxQuarantineRoot = "/_superwisdom-retired"

func quarantineRoot(directory string) string {
	if !filepath.IsAbs(directory) {
		return ""
	}
	return linuxQuarantineRoot
}

// sameVolume compares the st_dev of the nearest existing ancestor of each
// path. POSIX paths have no drive letter, and the project directory or the
// quarantine root may not exist yet, so stat the parent chain instead.
func sameVolume(left, right string) bool {
	leftDevice, leftOK := nearestDevice(left)
	rightDevice, rightOK := nearestDevice(right)
	return leftOK && rightOK && leftDevice == rightDevice
}

func nearestDevice(path string) (uint64, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return 0, false
	}
	for {
		info, err := os.Stat(path)
		if err == nil {
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !ok {
				return 0, false
			}
			return uint64(stat.Dev), true
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return 0, false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return 0, false
		}
		path = parent
	}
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
