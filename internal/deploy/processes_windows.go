//go:build windows

package deploy

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type appProcess struct {
	PID  uint32
	Path string
}

// stopProcessesUnderApp waits for processes whose executable lives inside
// <installRoot>\app to exit, then terminates whatever is left. WinSW stops only
// the process it started; a grandchild process (for example a core process
// spawned by the app) can survive with its working directory inside app and
// block the following directory rename with "Access is denied".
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
			if len(processesUnder(appRoot)) == 0 {
				return 0, nil
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}

	terminated := 0
	for round := 0; round < 3; round++ {
		remaining := processesUnder(appRoot)
		if len(remaining) == 0 {
			return terminated, nil
		}
		for _, process := range remaining {
			if err := terminateProcess(process.PID); err == nil {
				terminated++
			}
		}
		time.Sleep(250 * time.Millisecond)
	}

	deadline := time.Now().Add(wait)
	for {
		remaining := processesUnder(appRoot)
		if len(remaining) == 0 {
			return terminated, nil
		}
		if !time.Now().Before(deadline) {
			names := make([]string, 0, len(remaining))
			for _, process := range remaining {
				names = append(names, fmt.Sprintf("%d (%s)", process.PID, process.Path))
			}
			sort.Strings(names)
			return terminated, fmt.Errorf("仍有进程未退出：%s", strings.Join(names, "、"))
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func processesUnder(root string) []appProcess {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)

	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	var processes []appProcess
	current := uint32(os.Getpid())
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		pid := entry.ProcessID
		if pid == 0 || pid == 4 || pid == current {
			continue
		}
		image, err := processImagePath(pid)
		if err != nil || image == "" {
			continue
		}
		if pathWithin(image, root) {
			processes = append(processes, appProcess{PID: pid, Path: image})
		}
	}
	return processes
}

func processImagePath(pid uint32) (string, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)

	buffer := make([]uint16, 32768)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return "", err
	}
	if size == 0 {
		return "", nil
	}
	return windows.UTF16ToString(buffer[:size]), nil
}

func terminateProcess(pid uint32) error {
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return windows.TerminateProcess(handle, 1)
}
