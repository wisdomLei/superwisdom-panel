package deploy

import (
	"fmt"
	"strings"
	"testing"
)

func validSourceRelease() Release {
	return Release{
		Contract:    ReleaseContract,
		ID:          "sample-app",
		Version:     "1.2.3",
		Name:        "Sample App",
		Description: "test fixture",
		Homepage:    "https://sample.panel.example.com",
		Health:      "http://127.0.0.1:32123/healthz",
		Build: &BuildSpec{
			Command: "go",
			Args:    []string{"build", "./cmd/sample"},
		},
		Package: PackageSpec{Include: []string{"dist/**"}},
		Service: ServiceSpec{
			Name:             "SuperWisdom.Sample",
			Entrypoint:       "dist/sample.exe",
			WorkingDirectory: ".",
			Environment: map[string]string{
				"SWP_ENV_FILE": `D:\SuperWisdomApps\sample\config\app.env`,
			},
			Arguments: []string{"--listen", "127.0.0.1:32123"},
		},
		Backup: BackupSpec{Mode: "copy"},
		Ingress: &IngressSpec{
			Host:     "sample.panel.example.com",
			Upstream: "127.0.0.1:32123",
		},
	}
}

func TestReleaseValidateAndSanitize(t *testing.T) {
	item := validSourceRelease()
	item.Normalize()
	if err := item.Validate(true); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if got := BackupKeep(item); got != 2 {
		t.Fatalf("BackupKeep() = %d, want 2", got)
	}

	sanitized := item.Sanitized()
	if sanitized.Build != nil {
		t.Fatal("Sanitized() retained build command")
	}
	data, err := MarshalRelease(item)
	if err != nil {
		t.Fatalf("MarshalRelease() error = %v", err)
	}
	if strings.Contains(string(data), `"build"`) {
		t.Fatalf("sanitized release contains build: %s", data)
	}
	parsed, err := ParseRelease(data, false)
	if err != nil {
		t.Fatalf("ParseRelease(sanitized) error = %v", err)
	}
	if parsed.ID != item.ID || parsed.Version != item.Version {
		t.Fatalf("parsed release = %#v", parsed)
	}
	if parsed.Backup.Mode != "copy" || BackupKeep(parsed) != 2 {
		t.Fatalf("backup defaults not preserved: %#v", parsed.Backup)
	}
	if got := parsed.Service.Environment["SWP_ENV_FILE"]; got != `D:\SuperWisdomApps\sample\config\app.env` {
		t.Fatalf("environment was not preserved: %q", got)
	}
	sanitized.Service.Environment["SWP_ENV_FILE"] = "changed"
	if item.Service.Environment["SWP_ENV_FILE"] == "changed" {
		t.Fatal("Sanitized() did not deep-copy service.environment")
	}
}

func TestReleaseValidationRejectsUnsafeInputs(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Release)
		want   string
	}{
		{
			name: "absolute entrypoint",
			change: func(item *Release) {
				item.Service.Entrypoint = `C:\Windows\system32\cmd.exe`
			},
			want: "service.entrypoint",
		},
		{
			name: "traversal argument",
			change: func(item *Release) {
				item.Service.Arguments = []string{"..\\outside"}
			},
			want: "service.arguments[0]",
		},
		{
			name: "public health target",
			change: func(item *Release) {
				item.Health = "https://example.com/healthz"
			},
			want: "health",
		},
		{
			name: "remote ingress upstream",
			change: func(item *Release) {
				item.Ingress.Upstream = "192.0.2.10:32123"
			},
			want: "ingress.upstream",
		},
		{
			name: "reserved data directory",
			change: func(item *Release) {
				item.Data.Directories = []string{"app/cache"}
			},
			want: "data.directories[0]",
		},
		{
			name: "invalid environment name",
			change: func(item *Release) {
				item.Service.Environment = map[string]string{"BAD-NAME": "value"}
			},
			want: "service.environment",
		},
		{
			name: "environment line break",
			change: func(item *Release) {
				item.Service.Environment = map[string]string{"SAFE": "first\nsecond"}
			},
			want: "service.environment",
		},
		{
			name: "reserved log environment",
			change: func(item *Release) {
				item.Service.Environment = map[string]string{"swp_log_dir": `D:\elsewhere`}
			},
			want: "service.environment",
		},
		{
			name: "too many environment variables",
			change: func(item *Release) {
				item.Service.Environment = make(map[string]string)
				for index := 0; index <= maxServiceEnvironment; index++ {
					item.Service.Environment[fmt.Sprintf("VALUE_%d", index)] = "set"
				}
			},
			want: "service.environment",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			item := validSourceRelease()
			test.change(&item)
			item.Normalize()
			err := item.Validate(true)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Validate() error = %v, want field %q", err, test.want)
			}
		})
	}
}

func TestGlobMatchesRecursivePattern(t *testing.T) {
	if !globMatches("web/**", "web/static/app.js") {
		t.Fatal("web/** did not match nested file")
	}
	if !globMatches("web/**/app.js", "web/static/js/app.js") {
		t.Fatal("web/**/app.js did not match nested file")
	}
	if globMatches("web/*.js", "web/static/app.js") {
		t.Fatal("web/*.js matched a nested directory")
	}
}
