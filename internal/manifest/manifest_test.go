package manifest

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

// platformPath picks a path that is valid for the platform running the test.
func platformPath(windows, linux string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return linux
}

const validManifest = `{
  "$schema": "https://panel.example.com/contract/v1/schema.json",
  "schemaVersion": 1,
  "id": "sample-app",
  "name": "Sample App",
  "description": "Private family photos",
  "homepage": "https://sample.panel.example.com",
  "icon": "https://sample.panel.example.com/favicon.svg",
  "tags": ["Photos", "Family"],
  "version": "1.2.3",
  "health": "http://127.0.0.1:32683/api/health",
  "control": {
    "type": "windows-service",
    "target": "SuperWisdom.SampleApp",
    "actions": ["start", "stop", "restart"]
  },
  "runtime": {
    "port": 32683,
    "startTimeoutSeconds": 30
  }
}`

func TestParseValidManifest(t *testing.T) {
	item, err := Parse([]byte(validManifest))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if item.ID != "sample-app" {
		t.Fatalf("ID = %q", item.ID)
	}
	if got, want := item.Tags, []string{"photos", "family"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("Tags = %#v, want %#v", got, want)
	}
	if item.Control.Type != "windows-service" {
		t.Fatalf("Control.Type = %q", item.Control.Type)
	}
	if !item.HasAction("restart") {
		t.Fatal("HasAction(restart) = false")
	}
	if err := item.ValidateHealthTarget(false); err != nil {
		t.Fatalf("ValidateHealthTarget() error = %v", err)
	}
}

func TestParseDefaultsControlToNone(t *testing.T) {
	payload := manifestMap(t)
	delete(payload, "control")
	item, err := Parse(marshalMap(t, payload))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if item.Control.Type != "none" {
		t.Fatalf("Control.Type = %q, want none", item.Control.Type)
	}
}

func TestParseManagement(t *testing.T) {
	directory := platformPath(`D:\sample-app`, "/srv/sample-app")
	logsDirectory := platformPath(`logs\winsw`, "logs/winsw")
	payload := manifestMap(t)
	payload["management"] = map[string]any{
		"directory": directory,
		"logs":      map[string]any{"directory": logsDirectory},
		"uninstall": map[string]any{"mode": "quarantine"},
	}
	item, err := Parse(marshalMap(t, payload))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if item.Management == nil || item.Management.Directory != directory {
		t.Fatalf("Management = %#v", item.Management)
	}
	if item.Management.Uninstall == nil || item.Management.Uninstall.Mode != "quarantine" {
		t.Fatalf("Management.Uninstall = %#v", item.Management.Uninstall)
	}
	if item.Management.Logs == nil || item.Management.Logs.Directory != logsDirectory {
		t.Fatalf("Management.Logs = %#v", item.Management.Logs)
	}

	payload["management"] = map[string]any{"directory": platformPath(`D:\view-only`, "/srv/view-only")}
	item, err = Parse(marshalMap(t, payload))
	if err != nil {
		t.Fatalf("Parse(view-only) error = %v", err)
	}
	if item.Management == nil || item.Management.Uninstall != nil {
		t.Fatalf("view-only Management = %#v", item.Management)
	}
}

func TestParseRejectsUnknownFieldsAndTrailingValues(t *testing.T) {
	payload := manifestMap(t)
	payload["unexpected"] = true
	if _, err := Parse(marshalMap(t, payload)); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown field error = %v", err)
	}

	if _, err := Parse([]byte(validManifest + `{}`)); err == nil || !strings.Contains(err.Error(), "trailing") {
		t.Fatalf("trailing value error = %v", err)
	}
}

func TestParseValidationErrors(t *testing.T) {
	tests := []struct {
		name        string
		change      func(map[string]any)
		wantErr     string
		windowsOnly bool
	}{
		{
			name: "wrong schema version",
			change: func(payload map[string]any) {
				payload["schemaVersion"] = 2
			},
			wantErr: "schemaVersion",
		},
		{
			name: "invalid id",
			change: func(payload map[string]any) {
				payload["id"] = "Family_Album"
			},
			wantErr: "id",
		},
		{
			name: "missing name",
			change: func(payload map[string]any) {
				payload["name"] = " "
			},
			wantErr: "name",
		},
		{
			name: "description too long",
			change: func(payload map[string]any) {
				payload["description"] = strings.Repeat("a", 281)
			},
			wantErr: "description",
		},
		{
			name: "version too long",
			change: func(payload map[string]any) {
				payload["version"] = strings.Repeat("v", 65)
			},
			wantErr: "version",
		},
		{
			name: "homepage credentials",
			change: func(payload map[string]any) {
				payload["homepage"] = "https://user" + ":pass" + "@example.test"
			},
			wantErr: "credentials",
		},
		{
			name: "remote plain http icon",
			change: func(payload map[string]any) {
				payload["icon"] = "http://example.test/icon.svg"
			},
			wantErr: "must use https",
		},
		{
			name: "duplicate normalized tag",
			change: func(payload map[string]any) {
				payload["tags"] = []any{"Photos", "photos"}
			},
			wantErr: "duplicate tag",
		},
		{
			name: "control none with target",
			change: func(payload map[string]any) {
				payload["control"] = map[string]any{"type": "none", "target": "SuperWisdom.SampleApp"}
			},
			wantErr: "control.target",
		},
		{
			name: "unregistered control type",
			change: func(payload map[string]any) {
				payload["control"] = map[string]any{"type": "docker"}
			},
			wantErr: "control.type",
		},
		{
			name: "service outside superwisdom namespace",
			change: func(payload map[string]any) {
				payload["control"] = map[string]any{
					"type":    "windows-service",
					"target":  "SampleApp",
					"actions": []any{"start"},
				}
			},
			wantErr: "SuperWisdom.*",
		},
		{
			name: "unsupported action",
			change: func(payload map[string]any) {
				payload["control"] = map[string]any{
					"type":    "windows-service",
					"target":  "SuperWisdom.SampleApp",
					"actions": []any{"explode"},
				}
			},
			wantErr: "control.actions[0]",
		},
		{
			name: "invalid runtime port",
			change: func(payload map[string]any) {
				payload["runtime"] = map[string]any{"port": 70000}
			},
			wantErr: "runtime.port",
		},
		{
			name: "invalid start timeout",
			change: func(payload map[string]any) {
				payload["runtime"] = map[string]any{"startTimeoutSeconds": 601}
			},
			wantErr: "runtime.startTimeoutSeconds",
		},
		{
			name: "management requires windows service control",
			change: func(payload map[string]any) {
				payload["control"] = map[string]any{"type": "none"}
				payload["management"] = map[string]any{"directory": platformPath(`D:\sample-app`, "/srv/sample-app")}
			},
			wantErr: "management",
		},
		{
			name: "management relative directory",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{"directory": `sample-app`}
			},
			wantErr: "absolute",
		},
		{
			name: "management UNC directory",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{"directory": `\\server\share\sample-app`}
			},
			wantErr:     "UNC",
			windowsOnly: true,
		},
		{
			name: "management device directory",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{"directory": `\\?\D:\sample-app`}
			},
			wantErr:     "device",
			windowsOnly: true,
		},
		{
			name: "management volume root",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{"directory": `D:\`}
			},
			wantErr:     "volume root",
			windowsOnly: true,
		},
		{
			name: "management unsupported uninstall mode",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{
					"directory": platformPath(`D:\sample-app`, "/srv/sample-app"),
					"uninstall": map[string]any{"mode": "delete"},
				}
			},
			wantErr: "management.uninstall.mode",
		},
		{
			name: "management logs absolute directory",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{
					"directory": platformPath(`D:\sample-app`, "/srv/sample-app"),
					"logs":      map[string]any{"directory": `D:\sample-app\logs`},
				}
			},
			wantErr: "management.logs.directory",
		},
		{
			name: "management logs UNC directory",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{
					"directory": platformPath(`D:\sample-app`, "/srv/sample-app"),
					"logs":      map[string]any{"directory": `\\server\share\logs`},
				}
			},
			wantErr: "management.logs.directory",
		},
		{
			name: "management logs device directory",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{
					"directory": platformPath(`D:\sample-app`, "/srv/sample-app"),
					"logs":      map[string]any{"directory": `\\?\D:\logs`},
				}
			},
			wantErr: "management.logs.directory",
		},
		{
			name: "management logs drive relative",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{
					"directory": platformPath(`D:\sample-app`, "/srv/sample-app"),
					"logs":      map[string]any{"directory": `C:logs`},
				}
			},
			wantErr: "management.logs.directory",
		},
		{
			name: "management logs parent traversal",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{
					"directory": platformPath(`D:\sample-app`, "/srv/sample-app"),
					"logs":      map[string]any{"directory": `logs\..\secrets`},
				}
			},
			wantErr: "management.logs.directory",
		},
		{
			name: "management logs alternate data stream",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{
					"directory": platformPath(`D:\sample-app`, "/srv/sample-app"),
					"logs":      map[string]any{"directory": `logs\app.log:secret`},
				}
			},
			wantErr: "management.logs.directory",
		},
		{
			name: "management logs empty directory",
			change: func(payload map[string]any) {
				payload["management"] = map[string]any{
					"directory": platformPath(`D:\sample-app`, "/srv/sample-app"),
					"logs":      map[string]any{"directory": " "},
				}
			},
			wantErr: "management.logs.directory",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.windowsOnly && runtime.GOOS != "windows" {
				t.Skip("Windows path validation")
			}
			payload := manifestMap(t)
			test.change(payload)
			_, err := Parse(marshalMap(t, payload))
			if err == nil {
				t.Fatal("Parse() error = nil")
			}
			if !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("Parse() error = %q, want substring %q", err, test.wantErr)
			}
		})
	}
}

func TestValidateHealthTarget(t *testing.T) {
	tests := []struct {
		name        string
		health      string
		allowRemote bool
		wantErr     bool
	}{
		{name: "loopback", health: "http://127.0.0.1:8000/health"},
		{name: "localhost ipv6", health: "http://[::1]:8000/health"},
		{name: "private disabled", health: "http://10.0.0.20:8000/health", wantErr: true},
		{name: "private enabled", health: "http://10.0.0.20:8000/health", allowRemote: true},
		{name: "public enabled", health: "http://203.0.113.4/health", allowRemote: true, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			item := Manifest{Health: test.health}
			err := item.ValidateHealthTarget(test.allowRemote)
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateHealthTarget() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

const validManifestV2 = `{
  "$schema": "https://panel.example.com/contract/v2/schema.json",
  "schemaVersion": 2,
  "id": "sample-app",
  "name": "Sample App",
  "homepage": "https://sample.panel.example.com",
  "control": {
    "type": "service",
    "actions": ["start", "stop", "restart"],
    "windows": { "service": "SuperWisdom.SampleApp" },
    "linux": { "unit": "superwisdom-sample-app.service" }
  }
}`

func TestParseV2DualPlatformControl(t *testing.T) {
	item, err := Parse([]byte(validManifestV2))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if item.Control.Type != "service" || !item.Control.IsService() {
		t.Fatalf("Control = %#v", item.Control)
	}
	if item.Control.Windows == nil || item.Control.Windows.Service != "SuperWisdom.SampleApp" {
		t.Fatalf("Windows = %#v", item.Control.Windows)
	}
	if item.Control.Linux == nil || item.Control.Linux.Unit != "superwisdom-sample-app.service" {
		t.Fatalf("Linux = %#v", item.Control.Linux)
	}
}

func TestResolveUsesRunningPlatform(t *testing.T) {
	item, err := Parse([]byte(validManifestV2))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	item.Resolve("windows")
	if !item.Control.ServiceAvailable || item.Control.Service != "SuperWisdom.SampleApp" {
		t.Fatalf("windows resolve = %#v", item.Control)
	}
	item.Resolve("linux")
	if !item.Control.ServiceAvailable || item.Control.Service != "superwisdom-sample-app.service" {
		t.Fatalf("linux resolve = %#v", item.Control)
	}
	item.Resolve("darwin")
	if item.Control.ServiceAvailable || item.Control.Service != "" {
		t.Fatalf("darwin resolve = %#v", item.Control)
	}
}

func TestResolveV1ManifestHasNoLinuxTarget(t *testing.T) {
	item, err := Parse([]byte(validManifest))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	item.Resolve("linux")
	if item.Control.ServiceAvailable || item.Control.Service != "" {
		t.Fatalf("v1 on linux resolve = %#v", item.Control)
	}
	item.Resolve("windows")
	if !item.Control.ServiceAvailable || item.Control.Service != "SuperWisdom.SampleApp" {
		t.Fatalf("v1 on windows resolve = %#v", item.Control)
	}
}

func TestParseV2SinglePlatformControl(t *testing.T) {
	for _, platform := range []string{"windows", "linux"} {
		t.Run(platform, func(t *testing.T) {
			var payload map[string]any
			if err := json.Unmarshal([]byte(validManifestV2), &payload); err != nil {
				t.Fatal(err)
			}
			control := payload["control"].(map[string]any)
			if platform == "windows" {
				delete(control, "linux")
			} else {
				delete(control, "windows")
			}
			item, err := Parse(marshalMap(t, payload))
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			item.Resolve(platform)
			if !item.Control.ServiceAvailable {
				t.Fatalf("%s resolve not available: %#v", platform, item.Control)
			}
			other := "linux"
			if platform == "linux" {
				other = "windows"
			}
			item.Resolve(other)
			if item.Control.ServiceAvailable {
				t.Fatalf("%s manifest resolved on %s: %#v", platform, other, item.Control)
			}
		})
	}
}

func TestParseV2ValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		control map[string]any
		wantErr string
	}{
		{
			name: "missing platform target",
			control: map[string]any{
				"type":    "service",
				"actions": []any{"start"},
			},
			wantErr: "control",
		},
		{
			name: "empty actions",
			control: map[string]any{
				"type":    "service",
				"actions": []any{},
				"linux":   map[string]any{"unit": "superwisdom-sample.service"},
			},
			wantErr: "control.actions",
		},
		{
			name: "unsupported action",
			control: map[string]any{
				"type":    "service",
				"actions": []any{"explode"},
				"linux":   map[string]any{"unit": "superwisdom-sample.service"},
			},
			wantErr: "control.actions[0]",
		},
		{
			name: "invalid linux unit",
			control: map[string]any{
				"type":    "service",
				"actions": []any{"start"},
				"linux":   map[string]any{"unit": "Sample.service"},
			},
			wantErr: "control.linux.unit",
		},
		{
			name: "invalid windows service",
			control: map[string]any{
				"type":    "service",
				"actions": []any{"start"},
				"windows": map[string]any{"service": "SampleApp"},
			},
			wantErr: "control.windows.service",
		},
		{
			name: "windows unit field",
			control: map[string]any{
				"type":    "service",
				"actions": []any{"start"},
				"windows": map[string]any{"unit": "superwisdom-sample.service"},
			},
			wantErr: "control.windows.unit",
		},
		{
			name: "linux service field",
			control: map[string]any{
				"type":    "service",
				"actions": []any{"start"},
				"linux":   map[string]any{"service": "SuperWisdom.Sample"},
			},
			wantErr: "control.linux.service",
		},
		{
			name: "v1 type in v2",
			control: map[string]any{
				"type":    "windows-service",
				"actions": []any{"start"},
			},
			wantErr: "control.type",
		},
		{
			name: "target in v2",
			control: map[string]any{
				"type":    "service",
				"target":  "SuperWisdom.SampleApp",
				"actions": []any{"start"},
				"windows": map[string]any{"service": "SuperWisdom.SampleApp"},
			},
			wantErr: "control.target",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var payload map[string]any
			if err := json.Unmarshal([]byte(validManifestV2), &payload); err != nil {
				t.Fatal(err)
			}
			payload["control"] = test.control
			_, err := Parse(marshalMap(t, payload))
			if err == nil {
				t.Fatal("Parse() error = nil")
			}
			if !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("Parse() error = %q, want substring %q", err, test.wantErr)
			}
		})
	}
}

func TestParseV1RejectsV2Fields(t *testing.T) {
	payload := manifestMap(t)
	payload["control"] = map[string]any{
		"type":    "windows-service",
		"target":  "SuperWisdom.SampleApp",
		"actions": []any{"start"},
		"linux":   map[string]any{"unit": "superwisdom-sample.service"},
	}
	if _, err := Parse(marshalMap(t, payload)); err == nil || !strings.Contains(err.Error(), "control.linux") {
		t.Fatalf("Parse() error = %v", err)
	}
}

func TestValidateManagementDirectoryForPlatform(t *testing.T) {
	tests := []struct {
		goos    string
		raw     string
		wantErr string
	}{
		{goos: "windows", raw: `D:\sample-app`},
		{goos: "windows", raw: `C:/apps/sample-app`},
		{goos: "windows", raw: `\\server\share\sample-app`, wantErr: "UNC"},
		{goos: "windows", raw: `\\?\D:\sample-app`, wantErr: "UNC"},
		{goos: "windows", raw: `D:\`, wantErr: "volume root"},
		{goos: "windows", raw: `D:\a\..`, wantErr: "volume root"},
		{goos: "windows", raw: `D:relative`, wantErr: "absolute"},
		{goos: "windows", raw: `sample-app`, wantErr: "absolute"},
		{goos: "windows", raw: "", wantErr: "required"},
		{goos: "linux", raw: "/opt/sample-app"},
		{goos: "linux", raw: "/var/lib/superwisdom/app"},
		{goos: "linux", raw: "/", wantErr: "filesystem root"},
		{goos: "linux", raw: "opt/sample-app", wantErr: "POSIX"},
		{goos: "linux", raw: "sample-app", wantErr: "POSIX"},
		{goos: "linux", raw: "//server/share", wantErr: "network"},
		{goos: "linux", raw: "/opt//sample-app", wantErr: "empty"},
		{goos: "linux", raw: "/opt/sample-app/", wantErr: "empty"},
		{goos: "linux", raw: "/opt/../sample-app", wantErr: ".."},
		{goos: "linux", raw: "/opt/./sample-app", wantErr: "."},
		{goos: "linux", raw: "", wantErr: "required"},
	}
	for _, test := range tests {
		t.Run(test.goos+"/"+test.raw, func(t *testing.T) {
			err := validateManagementDirectoryFor(test.goos, test.raw)
			if test.wantErr == "" {
				if err != "" {
					t.Fatalf("validateManagementDirectoryFor(%q, %q) = %q", test.goos, test.raw, err)
				}
				return
			}
			if !strings.Contains(err, test.wantErr) {
				t.Fatalf("validateManagementDirectoryFor(%q, %q) = %q, want substring %q",
					test.goos, test.raw, err, test.wantErr)
			}
		})
	}
}

func manifestMap(t *testing.T) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(validManifest), &payload); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	return payload
}

func marshalMap(t *testing.T, payload map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return data
}
