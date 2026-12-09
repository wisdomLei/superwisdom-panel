package deploy

import (
	"strings"
	"testing"
)

func validV2Release() Release {
	return Release{
		Contract: ReleaseContractV2,
		ID:       "sample-app",
		Version:  "2.0.0",
		Name:     "Sample App",
		Homepage: "https://sample.panel.example.com",
		Health:   "http://127.0.0.1:32123/healthz",
		Build:    &BuildSpec{Command: "go"},
		Package:  PackageSpec{Include: []string{"dist/**"}},
		Service: ServiceSpec{
			Entrypoint:       "dist/sample",
			WorkingDirectory: ".",
			Windows:          &WindowsService{Name: "SuperWisdom.Sample"},
			Linux:            &LinuxService{Unit: "superwisdom-sample.service"},
		},
	}
}

// platformRelease returns a v2 release that can be uploaded and executed on
// both Windows and Linux CI runners.
func platformRelease() Release {
	return platformReleaseWithService("SuperWisdom.Sample", "superwisdom-sample.service")
}

func platformReleaseWithService(windowsService, linuxUnit string) Release {
	item := validSourceRelease()
	item.Contract = ReleaseContractV2
	item.Service.Name = ""
	item.Service.Windows = &WindowsService{Name: windowsService}
	item.Service.Linux = &LinuxService{Unit: linuxUnit}
	return item
}

func TestReleaseV2ResolvePerPlatform(t *testing.T) {
	item := validV2Release()
	item.Normalize()
	if err := item.Validate(true); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	item.Resolve("windows")
	if !item.ServiceAvailable || item.ServiceName != "SuperWisdom.Sample" {
		t.Fatalf("windows resolve = %q available=%v", item.ServiceName, item.ServiceAvailable)
	}
	item.Resolve("linux")
	if !item.ServiceAvailable || item.ServiceName != "superwisdom-sample.service" {
		t.Fatalf("linux resolve = %q available=%v", item.ServiceName, item.ServiceAvailable)
	}
	item.Resolve("darwin")
	if item.ServiceAvailable || item.ServiceName != "" {
		t.Fatalf("darwin resolve = %q available=%v", item.ServiceName, item.ServiceAvailable)
	}
}

func TestReleaseV1ResolvesOnlyOnWindows(t *testing.T) {
	item := validSourceRelease()
	item.Normalize()
	if err := item.Validate(true); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	item.Resolve("windows")
	if !item.ServiceAvailable || item.ServiceName != "SuperWisdom.Sample" {
		t.Fatalf("windows resolve = %q available=%v", item.ServiceName, item.ServiceAvailable)
	}
	item.Resolve("linux")
	if item.ServiceAvailable || item.ServiceName != "" {
		t.Fatalf("v1 on linux resolved to %q available=%v", item.ServiceName, item.ServiceAvailable)
	}
}

func TestReleaseV2ValidationRules(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Release)
		want   string
	}{
		{
			name: "v2 rejects service.name",
			change: func(item *Release) {
				item.Service.Name = "SuperWisdom.Legacy"
			},
			want: "service.name",
		},
		{
			name: "v2 requires a platform target",
			change: func(item *Release) {
				item.Service.Windows = nil
				item.Service.Linux = nil
			},
			want: "service",
		},
		{
			name: "invalid windows name",
			change: func(item *Release) {
				item.Service.Windows = &WindowsService{Name: "SampleApp"}
			},
			want: "service.windows.name",
		},
		{
			name: "invalid linux unit",
			change: func(item *Release) {
				item.Service.Linux = &LinuxService{Unit: "sample.service"}
			},
			want: "service.linux.unit",
		},
		{
			name: "v1 rejects platform blocks",
			change: func(item *Release) {
				item.Contract = ReleaseContractV1
			},
			want: "service.windows",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			item := validV2Release()
			test.change(&item)
			item.Normalize()
			err := item.Validate(true)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Validate() error = %v, want field %q", err, test.want)
			}
		})
	}
}

func TestParseReleaseAcceptsV1AndV2(t *testing.T) {
	v1 := `{
	  "contract": "superwisdom-deploy/v1",
	  "id": "legacy",
	  "version": "1.0.0",
	  "name": "Legacy",
	  "homepage": "https://legacy.panel.example.com",
	  "health": "http://127.0.0.1:1234/healthz",
	  "package": { "include": ["dist/**"] },
	  "service": { "name": "SuperWisdom.Legacy", "entrypoint": "dist/legacy.exe" }
	}`
	release, err := ParseRelease([]byte(v1), false)
	if err != nil {
		t.Fatalf("ParseRelease(v1) error = %v", err)
	}
	if release.Contract != ReleaseContractV1 {
		t.Fatalf("v1 contract = %q", release.Contract)
	}

	v2 := `{
	  "contract": "superwisdom-deploy/v2",
	  "id": "modern",
	  "version": "2.0.0",
	  "name": "Modern",
	  "homepage": "https://modern.panel.example.com",
	  "health": "http://127.0.0.1:1234/healthz",
	  "package": { "include": ["dist/**"] },
	  "service": {
	    "entrypoint": "dist/modern",
	    "windows": { "name": "SuperWisdom.Modern" },
	    "linux": { "unit": "superwisdom-modern.service" }
	  }
	}`
	parsed, err := ParseRelease([]byte(v2), false)
	if err != nil {
		t.Fatalf("ParseRelease(v2) error = %v", err)
	}
	if parsed.Contract != ReleaseContractV2 || !parsed.ServiceResolved {
		t.Fatalf("v2 parse = %#v", parsed)
	}
}

func TestReleaseHealthMessageIsPlatformNeutral(t *testing.T) {
	item := validSourceRelease()
	item.Health = "https://example.com/healthz"
	item.Normalize()
	err := item.Validate(true)
	if err == nil || strings.Contains(err.Error(), "Windows") {
		t.Fatalf("Validate() error = %v", err)
	}
	if !strings.Contains(err.Error(), "this host") {
		t.Fatalf("health error = %v, want neutral host message", err)
	}
}
