package deploy

import (
	"path/filepath"
	"testing"
)

func TestServiceOwnershipTargetsFirstInstallWalksRoot(t *testing.T) {
	root := filepath.Join("/opt", "superwisdom", "sample")
	walk, shallow := serviceOwnershipTargets(root, true, []string{"db/main"})
	if len(walk) != 1 || walk[0] != root {
		t.Fatalf("first install walk = %v, want only the install root", walk)
	}
	if len(shallow) != 0 {
		t.Fatalf("first install shallow = %v, want none", shallow)
	}
}

func TestServiceOwnershipTargetsUpgradeSkipsDataAndBackups(t *testing.T) {
	root := filepath.Join("/opt", "superwisdom", "sample")
	walk, shallow := serviceOwnershipTargets(root, false, []string{"db/main", "cache"})

	wantWalk := map[string]bool{
		filepath.Join(root, "app"):      true,
		filepath.Join(root, "releases"): true,
		filepath.Join(root, "config"):   true,
		filepath.Join(root, "logs"):     true,
		filepath.Join(root, "service"):  true,
	}
	if len(walk) != len(wantWalk) {
		t.Fatalf("upgrade walk = %v", walk)
	}
	for _, path := range walk {
		if !wantWalk[path] {
			t.Fatalf("upgrade walks unexpected path %q", path)
		}
	}

	wantShallow := []string{
		filepath.Join(root, "data"),
		filepath.Join(root, "data", "db"),
		filepath.Join(root, "data", "db", "main"),
		filepath.Join(root, "data", "cache"),
	}
	if len(shallow) != len(wantShallow) {
		t.Fatalf("upgrade shallow = %v, want %v", shallow, wantShallow)
	}
	for index, path := range shallow {
		if path != wantShallow[index] {
			t.Fatalf("shallow[%d] = %q, want %q", index, path, wantShallow[index])
		}
	}
}
