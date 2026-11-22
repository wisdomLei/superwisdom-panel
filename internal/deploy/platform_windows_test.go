//go:build windows

package deploy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCreateDirectoryLink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	link := filepath.Join(root, "link")
	if err := os.Mkdir(target, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "marker.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createDirectoryLink(target, link); err != nil {
		t.Fatalf("createDirectoryLink: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Remove(link)
	})
	if !entryIsReparsePoint(link) {
		t.Fatal("link is not a reparse point")
	}
	data, err := os.ReadFile(filepath.Join(link, "marker.txt"))
	if err != nil {
		t.Fatalf("read through link: %v", err)
	}
	if string(data) != "ok" {
		t.Fatalf("read through link = %q, want ok", data)
	}
}
