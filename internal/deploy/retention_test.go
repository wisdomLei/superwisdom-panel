package deploy

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneRetainedMovesOldReleasesAndBackups(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	for index, name := range []string{"release-1", "release-2", "release-3", "release-4"} {
		path := filepath.Join(root, "releases", name)
		if err := os.MkdirAll(path, 0o750); err != nil {
			t.Fatal(err)
		}
		stamp := base.Add(time.Duration(index) * time.Hour)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	for index, name := range []string{"backup-1", "backup-2", "backup-3"} {
		path := filepath.Join(root, "backups", name)
		if err := os.MkdirAll(path, 0o750); err != nil {
			t.Fatal(err)
		}
		stamp := base.Add(time.Duration(index) * time.Hour)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}

	manager := &Manager{
		releaseRetention: 3,
		movePath:         os.Rename,
	}
	release := validSourceRelease()
	release.Backup.Mode = "copy"
	release.Backup.Keep = 2
	if warning := manager.pruneRetained(root, release); warning != "" {
		t.Fatalf("pruneRetained() warning = %s", warning)
	}

	assertDirectories(t, filepath.Join(root, "releases"), []string{"release-4", "release-3", releaseRetainedDirectory})
	assertDirectories(t, filepath.Join(root, "releases", releaseRetainedDirectory), []string{"release-2", "release-1"})
	assertDirectories(t, filepath.Join(root, "backups"), []string{"backup-3", "backup-2", releaseRetainedDirectory})
	assertDirectories(t, filepath.Join(root, "backups", releaseRetainedDirectory), []string{"backup-1"})
}

func assertDirectories(t *testing.T, root string, want []string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read %s: %v", root, err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	if len(names) != len(want) {
		t.Fatalf("%s contains %v, want %v", root, names, want)
	}
	for _, expected := range want {
		found := false
		for _, name := range names {
			if name == expected {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s is missing %s: %v", root, expected, names)
		}
	}
}
