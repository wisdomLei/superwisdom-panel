package deploy

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCreateValidateAndExtractPackage(t *testing.T) {
	root := t.TempDir()
	payloadDir := filepath.Join(root, "dist")
	if err := os.MkdirAll(filepath.Join(payloadDir, "templates"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payloadDir, "sample.exe"), []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payloadDir, "templates", "index.html"), []byte("<h1>ok</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("not packaged"), 0o600); err != nil {
		t.Fatal(err)
	}

	item := validSourceRelease()
	item.Package.Include = []string{"dist/**"}
	item.Service.WorkingDirectory = "dist"
	output := filepath.Join(root, "sample.zip")
	created, err := CreatePackage(item, root, output)
	if err != nil {
		t.Fatalf("CreatePackage() error = %v", err)
	}
	if created.Size <= 0 || len(created.Hash) != 64 {
		t.Fatalf("CreatePackage() info = %#v", created)
	}
	if len(created.Entries) != 2 {
		t.Fatalf("package entries = %v", created.Entries)
	}

	validated, err := ValidatePackageFile(output, DefaultPackageMaxBytes)
	if err != nil {
		t.Fatalf("ValidatePackageFile() error = %v", err)
	}
	if validated.Hash != created.Hash {
		t.Fatalf("hash = %s, want %s", validated.Hash, created.Hash)
	}
	if validated.Release.Build != nil {
		t.Fatal("validated release retained build command")
	}

	destination := filepath.Join(root, "app")
	if err := ExtractPackage(output, destination); err != nil {
		t.Fatalf("ExtractPackage() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(destination, "dist", "templates", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "<h1>ok</h1>" {
		t.Fatalf("extracted data = %q", data)
	}

	if err := ExtractPackage(output, destination); err == nil {
		t.Fatal("ExtractPackage() accepted a non-empty destination")
	}
}

func TestValidatePackageRejectsTraversal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traversal.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	releaseData, err := MarshalRelease(validSourceRelease())
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := writer.Create(packageManifestName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manifest.Write(releaseData); err != nil {
		t.Fatal(err)
	}
	entry, err := writer.Create("payload/../outside.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("bad")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidatePackageFile(path, DefaultPackageMaxBytes); err == nil {
		t.Fatalf("ValidatePackageFile() error = %v", err)
	}
}

func TestValidatePackageRejectsDuplicateCaseInsensitiveEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "duplicate.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, name := range []string{"release.json", "release.json"} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "release.json" {
			data, err := MarshalRelease(validSourceRelease())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write(data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidatePackageFile(path, DefaultPackageMaxBytes); err == nil {
		t.Fatal("ValidatePackageFile() accepted duplicate entries")
	}
}

func TestValidatePackageSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "too-large.zip")
	data := bytes.Repeat([]byte("x"), 1024)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidatePackageFile(path, int64(len(data)-1)); err == nil {
		t.Fatal("ValidatePackageFile() accepted an oversized package")
	}
}
