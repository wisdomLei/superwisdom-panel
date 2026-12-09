//go:build linux

package deploy

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestScanProcProcessesUsesExeAndCwd(t *testing.T) {
	root := t.TempDir()
	appRoot := filepath.Join(root, "app")
	if err := os.MkdirAll(appRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	procRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(procRoot, "41001"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A process whose working directory is inside app.
	if err := os.Symlink(appRoot, filepath.Join(procRoot, "41001", "cwd")); err != nil {
		t.Skipf("cannot create proc symlinks on this host: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(procRoot, "41001", "exe")); err != nil {
		t.Fatal(err)
	}
	// A process that only has an executable inside app.
	if err := os.MkdirAll(filepath.Join(procRoot, "41002"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(appRoot, "sample"), filepath.Join(procRoot, "41002", "exe")); err != nil {
		t.Fatal(err)
	}
	// systemd and the panel itself must be skipped.
	if err := os.MkdirAll(filepath.Join(procRoot, "2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/lib/systemd/systemd", filepath.Join(procRoot, "2", "exe")); err != nil {
		t.Fatal(err)
	}
	self := strconv.Itoa(os.Getpid())
	if err := os.MkdirAll(filepath.Join(procRoot, self), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(appRoot, "panel"), filepath.Join(procRoot, self, "exe")); err != nil {
		t.Fatal(err)
	}

	processes := scanProcProcesses(procRoot, appRoot)
	pids := make(map[uint32]bool, len(processes))
	for _, process := range processes {
		pids[process.PID] = true
	}
	if !pids[41001] || !pids[41002] {
		t.Fatalf("scanned processes = %#v", processes)
	}
	if pids[2] || pids[uint32(os.Getpid())] {
		t.Fatalf("scanner did not skip systemd or itself: %#v", processes)
	}
}

func TestScanProcProcessesIgnoresDeletedSuffix(t *testing.T) {
	root := t.TempDir()
	appRoot := filepath.Join(root, "app")
	if err := os.MkdirAll(appRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	procRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(procRoot, "777"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(appRoot, "sample")+" (deleted)", filepath.Join(procRoot, "777", "exe")); err != nil {
		t.Skipf("cannot create proc symlinks on this host: %v", err)
	}
	processes := scanProcProcesses(procRoot, appRoot)
	if len(processes) != 1 || processes[0].PID != 777 {
		t.Fatalf("scanned processes = %#v", processes)
	}
	if processes[0].Path != filepath.Join(appRoot, "sample") {
		t.Fatalf("path = %q", processes[0].Path)
	}
}
