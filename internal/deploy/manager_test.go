package deploy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/control"
)

type testControl struct {
	status  control.Status
	execute error
}

func (c *testControl) Available() bool {
	return true
}

func (c *testControl) Status(_ context.Context, _ string) control.Status {
	return c.status
}

func (c *testControl) Execute(_ context.Context, _ string, _ control.Action, _ time.Duration) (control.Status, error) {
	return c.status, c.execute
}

func (c *testControl) Delete(_ context.Context, _ string) error {
	return nil
}

type deploymentFixture struct {
	manager     *Manager
	control     *testControl
	packagePath string
	packageHash string
	release     Release
}

func newDeploymentFixture(t *testing.T) deploymentFixture {
	t.Helper()
	root := t.TempDir()
	servicesDir := filepath.Join(root, "services.d")
	deployRoot := filepath.Join(root, "SuperWisdomApps")
	stateDir := filepath.Join(root, "state")
	for _, directory := range []string{servicesDir, deployRoot} {
		if err := os.MkdirAll(directory, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	winsw := filepath.Join(root, "winsw.exe")
	if err := os.WriteFile(winsw, []byte("fake winsw"), 0o600); err != nil {
		t.Fatal(err)
	}
	controlManager := &testControl{status: control.Status{
		State:     "stopped",
		Available: true,
		Missing:   true,
	}}
	manager, err := New(Options{
		ServicesDir:       servicesDir,
		DeployRoot:        deployRoot,
		ManagedRoots:      []string{root},
		ProtectedServices: []string{"SuperWisdom.Nginx", "superwisdom-nginx.service", "SuperWisdom.Panel", "superwisdom-panel.service"},
		WinSWExe:          winsw,
		StateDir:          stateDir,
		Control:           controlManager,
		IngressDomain:     "panel.example.com",
		AvailableDisk: func(string) (uint64, error) {
			return 1 << 40, nil
		},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	projectRoot := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(projectRoot, "dist"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "dist", "sample.exe"), []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := platformRelease()
	packagePath := filepath.Join(root, "sample.zip")
	info, err := CreatePackage(release, projectRoot, packagePath)
	if err != nil {
		t.Fatalf("CreatePackage() error = %v", err)
	}
	return deploymentFixture{
		manager:     manager,
		control:     controlManager,
		packagePath: packagePath,
		packageHash: info.Hash,
		release:     info.Release,
	}
}

func (f deploymentFixture) upload(t *testing.T, serviceID string) Job {
	t.Helper()
	data, err := os.ReadFile(f.packagePath)
	if err != nil {
		t.Fatal(err)
	}
	job, err := f.manager.Upload(
		context.Background(),
		serviceID,
		f.packageHash,
		"test",
		bytes.NewReader(data),
	)
	if err != nil {
		t.Fatalf("Upload() error = %v", err)
	}
	return job
}

func TestDeploymentTokenScopeExpiryAndRevocation(t *testing.T) {
	fixture := newDeploymentFixture(t)
	now := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	fixture.manager.now = func() time.Time { return now }
	fixture.manager.tokenTTL = time.Hour

	created, err := fixture.manager.CreateToken("sample-app", "dev", "admin", "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateToken() error = %v", err)
	}
	if created.Value == "" {
		t.Fatal("CreateToken() returned an empty value")
	}
	if _, err := fixture.manager.AuthenticateToken(created.Value, "sample-app"); err != nil {
		t.Fatalf("AuthenticateToken() error = %v", err)
	}
	if _, err := fixture.manager.AuthenticateToken(created.Value, "other-app"); deploymentCode(err) != "token_scope" {
		t.Fatalf("scope error = %v", err)
	}
	if err := fixture.manager.RevokeToken(created.ID, "admin", "127.0.0.1"); err != nil {
		t.Fatalf("RevokeToken() error = %v", err)
	}
	if _, err := fixture.manager.AuthenticateToken(created.Value, "sample-app"); deploymentCode(err) != "token_expired" {
		t.Fatalf("revoked token error = %v", err)
	}

	expiring, err := fixture.manager.CreateToken("sample-app", "short", "admin", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := fixture.manager.AuthenticateToken(expiring.Value, "sample-app"); deploymentCode(err) != "token_expired" {
		t.Fatalf("expired token error = %v", err)
	}
}

func TestDeploymentUploadIsIdempotentAndValidatesPackage(t *testing.T) {
	fixture := newDeploymentFixture(t)
	first := fixture.upload(t, "sample-app")
	second := fixture.upload(t, "sample-app")
	if first.ID != second.ID {
		t.Fatalf("idempotent upload returned %s then %s", first.ID, second.ID)
	}

	data, err := os.ReadFile(fixture.packagePath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fixture.manager.Upload(
		context.Background(),
		"sample-app",
		strings.Repeat("0", 64),
		"test",
		bytes.NewReader(data),
	)
	if deploymentCode(err) != "hash_mismatch" {
		t.Fatalf("hash mismatch error = %v", err)
	}

	job, err := fixture.manager.Upload(
		context.Background(),
		"other-app",
		fixture.packageHash,
		"test",
		bytes.NewReader(data),
	)
	if deploymentCode(err) != "service_mismatch" {
		t.Fatalf("service mismatch result = %#v, error = %v", job, err)
	}
}

func TestDeploymentRejectsProtectedAndBusyApprovals(t *testing.T) {
	fixture := newDeploymentFixture(t)
	protected := platformReleaseWithService("SuperWisdom.Panel", "superwisdom-panel.service")
	protected.ID = "protected-app"
	projectRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectRoot, "dist"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "dist", "sample.exe"), []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	protectedPath := filepath.Join(t.TempDir(), "protected.zip")
	protectedInfo, err := CreatePackage(protected, projectRoot, protectedPath)
	if err != nil {
		t.Fatalf("CreatePackage(protected) error = %v", err)
	}
	data, err := os.ReadFile(protectedPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.manager.Upload(
		context.Background(),
		protected.ID,
		protectedInfo.Hash,
		"test",
		bytes.NewReader(data),
	); deploymentCode(err) != "protected" {
		t.Fatalf("protected upload error = %v", err)
	}

	job := fixture.upload(t, "sample-app")
	fixture.manager.mu.Lock()
	fixture.manager.activeID = job.ID
	fixture.manager.mu.Unlock()
	defer func() {
		fixture.manager.mu.Lock()
		fixture.manager.activeID = ""
		fixture.manager.mu.Unlock()
	}()
	_, err = fixture.manager.Approve(
		context.Background(),
		job.ID,
		job.ServiceID,
		job.PackageSHA256,
		"admin",
		"127.0.0.1",
	)
	if deploymentCode(err) != "deployment_busy" {
		t.Fatalf("busy approval error = %v", err)
	}
}

func deploymentCode(err error) string {
	var item *Error
	if errors.As(err, &item) {
		return item.Code
	}
	return ""
}

func TestDeploymentRejectsIngressOutsideConfiguredDomain(t *testing.T) {
	fixture := newDeploymentFixture(t)
	data, err := os.ReadFile(fixture.packagePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, domain := range []string{"other.example.com", ""} {
		fixture.manager.ingressDomain = domain
		_, err := fixture.manager.Upload(
			context.Background(),
			"sample-app",
			fixture.packageHash,
			"test",
			bytes.NewReader(data),
		)
		if deploymentCode(err) != "invalid_ingress" {
			t.Fatalf("domain %q: upload error = %v, want invalid_ingress", domain, err)
		}
	}
}
