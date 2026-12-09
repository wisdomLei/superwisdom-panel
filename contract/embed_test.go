package contract

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"testing"

	"github.com/wisdomLei/superwisdom-panel/internal/deploy"
)

func TestTemplateZip(t *testing.T) {
	tests := []struct {
		version string
		want    string
	}{
		{version: V1, want: VersionV1},
		{version: V2, want: Version},
	}
	for _, test := range tests {
		t.Run(test.version, func(t *testing.T) {
			data, err := TemplateZip(test.version)
			if err != nil {
				t.Fatalf("TemplateZip(%s) error = %v", test.version, err)
			}
			reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatalf("open zip: %v", err)
			}
			prefix := "superwisdom-contract-" + test.version + "/"

			files := make(map[string][]byte, len(reader.File))
			for _, file := range reader.File {
				if !strings.HasPrefix(file.Name, prefix) {
					t.Fatalf("unexpected zip entry %q", file.Name)
				}
				handle, err := file.Open()
				if err != nil {
					t.Fatalf("open %s: %v", file.Name, err)
				}
				var content bytes.Buffer
				if _, err := content.ReadFrom(handle); err != nil {
					handle.Close()
					t.Fatalf("read %s: %v", file.Name, err)
				}
				handle.Close()
				files[strings.TrimPrefix(file.Name, prefix)] = content.Bytes()
			}

			for _, name := range Files(test.version) {
				if _, ok := files[name]; !ok {
					t.Errorf("zip is missing %s", name)
				}
			}
			if got := strings.TrimSpace(string(files["version"])); got != test.want {
				t.Fatalf("version file = %q, want %q", got, test.want)
			}
		})
	}
}

func TestTemplateZipRejectsUnknownVersion(t *testing.T) {
	if _, err := TemplateZip("v9"); err == nil {
		t.Fatal("TemplateZip(v9) error = nil")
	}
}

func TestDeployTemplateMatchesReleaseContract(t *testing.T) {
	data, err := fs.ReadFile(FS, path.Join("v1", "superwisdom.deploy.template.json"))
	if err != nil {
		t.Fatal(err)
	}
	release, err := deploy.ParseRelease(data, true)
	if err != nil {
		t.Fatalf("ParseRelease(template) error = %v", err)
	}
	if release.ID == "" || release.Service.Name == "" {
		t.Fatalf("template parsed as %#v", release)
	}
}

func TestDeployTemplateV2MatchesReleaseContract(t *testing.T) {
	data, err := fs.ReadFile(FS, path.Join("v2", "superwisdom.deploy.template.json"))
	if err != nil {
		t.Fatal(err)
	}
	release, err := deploy.ParseRelease(data, true)
	if err != nil {
		t.Fatalf("ParseRelease(v2 template) error = %v", err)
	}
	if release.Contract != deploy.ReleaseContractV2 {
		t.Fatalf("template contract = %q", release.Contract)
	}
	if !release.ServiceResolved {
		t.Fatal("parsed template was not resolved for the running platform")
	}
	if release.WindowsServiceName() == "" || release.LinuxUnitName() == "" {
		t.Fatalf("template platforms = windows %q linux %q",
			release.WindowsServiceName(), release.LinuxUnitName())
	}
}

func TestOpenAPIIncludesCurrentEndpoints(t *testing.T) {
	data, err := fs.ReadFile(FS, path.Join("v1", "openapi.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
		Paths      map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode openapi.json: %v", err)
	}
	if document.Info.Version != VersionV1 {
		t.Fatalf("openapi version = %q, contract version = %q", document.Info.Version, VersionV1)
	}
	for _, endpoint := range []string{
		"/api/retired-services",
		"/api/retired-services/{key}",
		"/api/retired-services/{key}/delete",
		"/api/retired-deletions/{jobId}",
		"/api/agent/deployments",
		"/api/deployments",
		"/api/deployments/{jobId}/approve",
		"/api/deployments/{jobId}/reject",
		"/api/deployment-tokens",
	} {
		if _, ok := document.Paths[endpoint]; !ok {
			t.Errorf("openapi.json is missing %s", endpoint)
		}
	}
	for _, schema := range []string{
		"RetiredService",
		"RetiredDeleteRequest",
		"RetiredDeletionJob",
	} {
		if _, ok := document.Components.Schemas[schema]; !ok {
			t.Errorf("openapi.json is missing schema %s", schema)
		}
	}
}
