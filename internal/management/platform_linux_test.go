//go:build linux

package management

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSameVolumeUsesNearestExistingAncestorDevice(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "project", "data")
	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	if !sameVolume(nested, root) {
		t.Fatalf("sameVolume(%q, %q) = false, want true", nested, root)
	}
	missing := filepath.Join(root, "not-created", "child")
	if !sameVolume(missing, root) {
		t.Fatalf("sameVolume(%q, %q) = false, want true via the existing ancestor", missing, root)
	}
	if sameVolume("", root) {
		t.Fatal("sameVolume() = true for an empty path")
	}
}

func TestSameVolumeDistinguishesFilesystems(t *testing.T) {
	root := t.TempDir()
	if _, err := os.Stat("/proc"); err != nil {
		t.Skipf("/proc is not available: %v", err)
	}
	if sameVolume("/proc", root) {
		t.Skip("/proc and the temporary directory share a device on this host")
	}
	if !sameVolume(filepath.Join("/proc", "self", "missing"), "/proc") {
		t.Fatal("sameVolume() should resolve missing paths to the nearest existing ancestor")
	}
	if sameVolume(filepath.Join("/proc", "missing"), root) {
		t.Fatal("sameVolume() = true across /proc and the temporary directory")
	}
}

func TestLinuxQuarantineRootStaysOnTheRootFilesystem(t *testing.T) {
	if got := quarantineRoot("/opt/superwisdom/apps/sample"); got != "/_superwisdom-retired" {
		t.Fatalf("quarantineRoot() = %q", got)
	}
	if got := quarantineRoot("relative/path"); got != "" {
		t.Fatalf("quarantineRoot() = %q for a relative path", got)
	}
	if !sameVolume("/opt/superwisdom/apps/sample", "/_superwisdom-retired") {
		t.Fatal("the default deploy root and the quarantine root must report the same volume")
	}
}
