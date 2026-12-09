//go:build linux

package deploy

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const procRoot = "/proc"

// stopProcessesUnderApp terminates processes that still run from the app
// directory after systemd reports the unit stopped. A child process spawned by
// the app can survive and keep the directory busy, which would block the
// following rename. It sends SIGTERM first, waits, then SIGKILLs leftovers.
func stopProcessesUnderApp(installRoot string, grace, wait time.Duration) (int, error) {
	appRoot := filepath.Join(installRoot, "app")
	info, err := os.Lstat(appRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if !info.IsDir() || entryIsReparsePoint(appRoot) {
		return 0, nil
	}
	if grace > 0 {
		deadline := time.Now().Add(grace)
		for {
			if len(scanProcProcesses(procRoot, appRoot)) == 0 {
				return 0, nil
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}

	terminated := 0
	for _, process := range scanProcProcesses(procRoot, appRoot) {
		if err := unix.Kill(int(process.PID), unix.SIGTERM); err == nil {
			terminated++
		}
	}
	if waitForProcessesToExit(appRoot, wait) {
		return terminated, nil
	}
	for _, process := range scanProcProcesses(procRoot, appRoot) {
		_ = unix.Kill(int(process.PID), unix.SIGKILL)
	}
	if waitForProcessesToExit(appRoot, 2*time.Second) {
		return terminated, nil
	}
	remaining := scanProcProcesses(procRoot, appRoot)
	names := make([]string, 0, len(remaining))
	for _, process := range remaining {
		names = append(names, fmt.Sprintf("%d (%s)", process.PID, process.Path))
	}
	sort.Strings(names)
	return terminated, fmt.Errorf("仍有进程未退出：%s", strings.Join(names, "、"))
}

func waitForProcessesToExit(appRoot string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if len(scanProcProcesses(procRoot, appRoot)) == 0 {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
}
