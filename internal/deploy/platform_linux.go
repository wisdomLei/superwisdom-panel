//go:build linux

package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	userpkg "os/user"
	"path/filepath"
	"strconv"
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

func availableDiskBytes(path string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return stat.Bavail * uint64(stat.Bsize), nil
}

// makeEntrypointExecutable restores the executable bit that a zip produced on
// Windows may not carry.
func makeEntrypointExecutable(appPath string, release Release) error {
	entrypoint := filepath.Join(appPath, filepath.FromSlash(cleanRelative(release.Service.Entrypoint)))
	if err := os.Chmod(entrypoint, 0o755); err != nil {
		return fmt.Errorf("设置服务入口可执行权限：%w", err)
	}
	return nil
}

// applyServiceOwnership chowns deployment paths to the configured service
// user/group so the systemd unit can read the program and write its data.
//
// A first install walks the whole install root once. Upgrades only walk the
// directories this deployment replaced (app, releases, config, logs, service)
// so a large data/ or backups/ tree is not traversed on every upgrade. Data
// directories are still created by the deployment, so their path chain is
// chowned without recursing into existing data.
func applyServiceOwnership(root, user, group string, firstInstall bool, dataDirectories []string) error {
	user = strings.TrimSpace(user)
	group = strings.TrimSpace(group)
	if user == "" && group == "" {
		return nil
	}
	uid, gid := -1, -1
	if user != "" {
		account, err := userpkg.Lookup(user)
		if err != nil {
			return fmt.Errorf("查找服务用户 %s：%w", user, err)
		}
		value, err := strconv.Atoi(account.Uid)
		if err != nil {
			return fmt.Errorf("解析服务用户 %s 的 UID：%w", user, err)
		}
		uid = value
	}
	if group != "" {
		entry, err := userpkg.LookupGroup(group)
		if err != nil {
			return fmt.Errorf("查找服务用户组 %s：%w", group, err)
		}
		value, err := strconv.Atoi(entry.Gid)
		if err != nil {
			return fmt.Errorf("解析服务用户组 %s 的 GID：%w", group, err)
		}
		gid = value
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := chownServicePath(root, uid, gid); err != nil {
		return err
	}
	walk, shallow := serviceOwnershipTargets(root, firstInstall, dataDirectories)
	for _, path := range walk {
		if err := walkServiceOwnership(path, uid, gid); err != nil {
			return err
		}
	}
	for _, path := range shallow {
		if err := chownServicePath(path, uid, gid); err != nil {
			return err
		}
	}
	return nil
}

// walkServiceOwnership chowns path and everything below it. WalkDir does not
// follow the data-directory symlinks inside app, so a walked app tree never
// descends into persistent data.
func walkServiceOwnership(path string, uid, gid int) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return filepath.WalkDir(path, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := os.Lchown(current, uid, gid); err != nil {
			return fmt.Errorf("设置 %s 的属主：%w", current, err)
		}
		return nil
	})
}

func chownServicePath(path string, uid, gid int) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.Lchown(path, uid, gid); err != nil {
		return fmt.Errorf("设置 %s 的属主：%w", path, err)
	}
	return nil
}
