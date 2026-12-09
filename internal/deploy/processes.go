package deploy

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// appProcess is a process found under the deployment's app directory.
type appProcess struct {
	PID  uint32
	Path string
}

// scanProcProcesses inspects a procfs-shaped directory (/proc on Linux, or a
// fake root in tests) and returns processes whose executable or working
// directory lives under root. The panel's own process, PID 1, and systemd are
// skipped so a deployment can never terminate its supervisor.
func scanProcProcesses(procRoot, root string) []appProcess {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	current := os.Getpid()
	var processes []appProcess
	for _, entry := range entries {
		pid, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil || pid == 0 || pid == 1 || int(pid) == current {
			continue
		}
		dir := filepath.Join(procRoot, entry.Name())
		executable := readProcLink(filepath.Join(dir, "exe"))
		working := readProcLink(filepath.Join(dir, "cwd"))
		if executable != "" && filepath.Base(executable) == "systemd" {
			continue
		}
		for _, candidate := range []string{executable, working} {
			if candidate == "" {
				continue
			}
			if pathWithinOrEqual(candidate, root) {
				processes = append(processes, appProcess{PID: uint32(pid), Path: candidate})
				break
			}
		}
	}
	return processes
}

func readProcLink(path string) string {
	target, err := os.Readlink(path)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(target, " (deleted)")
}
