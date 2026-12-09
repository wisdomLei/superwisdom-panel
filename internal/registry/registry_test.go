package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadDir(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, "zebra.json", "zebra", "Zebra")
	writeManifest(t, dir, "sample-app.json", "sample-app", "Sample App")
	if err := os.WriteFile(filepath.Join(dir, "ignore.txt"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}

	snapshot := LoadDir(dir)
	if len(snapshot.Errors) != 0 {
		t.Fatalf("Errors = %#v", snapshot.Errors)
	}
	if len(snapshot.Services) != 2 {
		t.Fatalf("len(Services) = %d", len(snapshot.Services))
	}
	if snapshot.Services[0].Manifest.ID != "sample-app" || snapshot.Services[1].Manifest.ID != "zebra" {
		t.Fatalf("services are not sorted by name: %#v", snapshot.Services)
	}
}

func TestLoadDirResolvesControlForCurrentPlatform(t *testing.T) {
	dir := t.TempDir()
	const payload = `{
  "schemaVersion": 2,
  "id": "sample-app",
  "name": "Sample App",
  "homepage": "https://sample.panel.example.com",
  "control": {
    "type": "service",
    "actions": ["start"],
    "windows": {"service": "SuperWisdom.SampleApp"},
    "linux": {"unit": "superwisdom-sample-app.service"}
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "sample-app.json"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot := LoadDir(dir)
	if len(snapshot.Errors) != 0 || len(snapshot.Services) != 1 {
		t.Fatalf("snapshot = %#v", snapshot)
	}
	control := snapshot.Services[0].Manifest.Control
	want := ""
	switch runtime.GOOS {
	case "windows":
		want = "SuperWisdom.SampleApp"
	case "linux":
		want = "superwisdom-sample-app.service"
	}
	if control.Service != want || control.ServiceAvailable != (want != "") {
		t.Fatalf("resolved control = %#v, want service %q", control, want)
	}
}

func TestLoadDirReportsBadFilesIndividually(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, "good.json", "good", "Good")
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wrong-name.json"), []byte(manifestJSON("actual-id", "Actual")), 0o600); err != nil {
		t.Fatal(err)
	}

	snapshot := LoadDir(dir)
	if len(snapshot.Services) != 1 || snapshot.Services[0].Manifest.ID != "good" {
		t.Fatalf("Services = %#v", snapshot.Services)
	}
	if len(snapshot.Errors) != 2 {
		t.Fatalf("Errors = %#v", snapshot.Errors)
	}
	if snapshot.Errors[0].File != "broken.json" || snapshot.Errors[1].File != "wrong-name.json" {
		t.Fatalf("unexpected error order: %#v", snapshot.Errors)
	}
}

func TestLoadDirRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte(manifestJSON("linked", "Linked")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "linked.json")); err != nil {
		t.Skipf("cannot create symlink on this system: %v", err)
	}

	snapshot := LoadDir(dir)
	if len(snapshot.Services) != 0 {
		t.Fatalf("Services = %#v", snapshot.Services)
	}
	if len(snapshot.Errors) != 1 || snapshot.Errors[0].File != "linked.json" {
		t.Fatalf("Errors = %#v", snapshot.Errors)
	}
}

func TestLoadDirMissingDirectory(t *testing.T) {
	snapshot := LoadDir(filepath.Join(t.TempDir(), "missing"))
	if len(snapshot.Errors) != 1 || snapshot.Errors[0].Message != "services directory does not exist" {
		t.Fatalf("Errors = %#v", snapshot.Errors)
	}
}

func writeManifest(t *testing.T, dir, filename, id, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(manifestJSON(id, name)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func manifestJSON(id, name string) string {
	return fmt.Sprintf(`{
  "schemaVersion": 1,
  "id": %q,
  "name": %q,
  "homepage": "https://%s.panel.example.com"
}`, id, name, id)
}
