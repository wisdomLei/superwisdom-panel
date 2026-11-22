//go:build windows

package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestMain doubles as the child process used by
// TestStopProcessesUnderAppTerminatesLeftovers: the copied test binary is
// started with ATLAS_TEST_HOLD_CWD=1 and simply holds the directory open.
func TestMain(m *testing.M) {
	if os.Getenv("ATLAS_TEST_HOLD_CWD") == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestStopProcessesUnderAppTerminatesLeftovers(t *testing.T) {
	installRoot := t.TempDir()
	appRoot := filepath.Join(installRoot, "app")
	if err := os.MkdirAll(appRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	holder := filepath.Join(appRoot, "holder.exe")
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(holder, data, 0o700); err != nil {
		t.Fatal(err)
	}

	command := exec.Command(holder)
	command.Dir = appRoot
	command.Env = append(os.Environ(), "ATLAS_TEST_HOLD_CWD=1")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_, _ = command.Process.Wait()
	})
	time.Sleep(300 * time.Millisecond)

	terminated, err := stopProcessesUnderApp(installRoot, 0, 10*time.Second)
	if err != nil {
		t.Fatalf("stopProcessesUnderApp() error = %v", err)
	}
	if terminated < 1 {
		t.Fatalf("terminated = %d, want at least 1", terminated)
	}
	if leftover := processesUnder(appRoot); len(leftover) != 0 {
		t.Fatalf("processes still under app: %v", leftover)
	}
	backup := filepath.Join(installRoot, "releases", "old")
	if err := os.MkdirAll(filepath.Dir(backup), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(appRoot, backup); err != nil {
		t.Fatalf("rename app after stopping processes: %v", err)
	}
}
