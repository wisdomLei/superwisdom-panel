package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/auth"
	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/deploy"
	"github.com/wisdomLei/superwisdom-panel/internal/health"
)

type deploymentTestApp struct {
	app          *testApp
	deployment   *deploy.Manager
	packageBytes []byte
	packageHash  string
}

func newDeploymentTestApp(t *testing.T) deploymentTestApp {
	t.Helper()
	root := t.TempDir()
	servicesDir := filepath.Join(root, "services.d")
	deployRoot := filepath.Join(root, "SuperWisdomApps")
	for _, directory := range []string{servicesDir, deployRoot} {
		if err := os.MkdirAll(directory, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	winsw := filepath.Join(root, "winsw.exe")
	if err := os.WriteFile(winsw, []byte("fake winsw"), 0o600); err != nil {
		t.Fatal(err)
	}

	auditPath := filepath.Join(root, "audit", "actions.jsonl")
	auditLogger, err := audit.Open(auditPath)
	if err != nil {
		t.Fatalf("open audit log: %v", err)
	}
	t.Cleanup(func() { _ = auditLogger.Close() })

	controlManager := &fakeManager{status: control.Status{
		State:     "stopped",
		Available: true,
		Missing:   true,
	}}
	deploymentManager, err := deploy.New(deploy.Options{
		ServicesDir:       servicesDir,
		DeployRoot:        deployRoot,
		ManagedRoots:      []string{root},
		ProtectedServices: []string{"SuperWisdom.Nginx", "superwisdom-nginx.service", "SuperWisdom.Panel", "superwisdom-panel.service"},
		WinSWExe:          winsw,
		StateDir:          filepath.Join(root, "state"),
		Control:           controlManager,
		Audit:             auditLogger,
		IngressDomain:     "panel.example.com",
		AvailableDisk: func(string) (uint64, error) {
			return 1 << 40, nil
		},
	})
	if err != nil {
		t.Fatalf("deploy.New() error = %v", err)
	}

	authManager := auth.New("admin", "secret", time.Hour)
	catalog := NewCatalog(CatalogOptions{
		ServicesDir:    servicesDir,
		ControlEnabled: true,
		Checker:        health.New(200*time.Millisecond, false),
		Manager:        controlManager,
		CacheTTL:       time.Millisecond,
	})
	server, err := New(Options{
		Catalog:    catalog,
		Auth:       authManager,
		Audit:      auditLogger,
		Deployment: deploymentManager,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	packageBytes, packageHash := deploymentPackage(t)
	return deploymentTestApp{
		app: &testApp{
			server:    server,
			manager:   controlManager,
			auth:      authManager,
			auditPath: auditPath,
		},
		deployment:   deploymentManager,
		packageBytes: packageBytes,
		packageHash:  packageHash,
	}
}

func deploymentPackage(t *testing.T) ([]byte, string) {
	t.Helper()
	projectRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectRoot, "dist"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, "dist", "sample.exe"), []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := deploy.Release{
		Contract:    deploy.ReleaseContractV2,
		ID:          "sample-app",
		Version:     "1.0.0",
		Name:        "Sample App",
		Description: "HTTP deployment fixture",
		Homepage:    "https://sample.panel.example.com",
		Health:      "http://127.0.0.1:32123/healthz",
		Build:       &deploy.BuildSpec{Command: "go"},
		Package:     deploy.PackageSpec{Include: []string{"dist/**"}},
		Service: deploy.ServiceSpec{
			Entrypoint:       "dist/sample.exe",
			WorkingDirectory: ".",
			Windows:          &deploy.WindowsService{Name: "SuperWisdom.Sample"},
			Linux:            &deploy.LinuxService{Unit: "superwisdom-sample.service"},
		},
		Ingress: &deploy.IngressSpec{
			Host:     "sample.panel.example.com",
			Upstream: "127.0.0.1:32123",
		},
	}
	path := filepath.Join(t.TempDir(), "sample.zip")
	info, err := deploy.CreatePackage(release, projectRoot, path)
	if err != nil {
		t.Fatalf("CreatePackage() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data, info.Hash
}

func TestDeploymentHTTPWorkflow(t *testing.T) {
	fixture := newDeploymentTestApp(t)
	cookie := login(t, fixture.app)

	tokenRequest := deploymentJSONRequest(http.MethodPost, "/api/deployment-tokens", map[string]string{
		"serviceId": "sample-app",
		"label":     "test",
	})
	tokenRequest.AddCookie(cookie)
	tokenRecorder := perform(fixture.app.server, tokenRequest)
	if tokenRecorder.Code != http.StatusCreated {
		t.Fatalf("create token status = %d, body = %s", tokenRecorder.Code, tokenRecorder.Body.String())
	}
	var created deploy.CreatedToken
	decodeResponse(t, tokenRecorder, &created)
	if created.Value == "" || created.ServiceID != "sample-app" {
		t.Fatalf("created token = %#v", created)
	}

	listRequest := httptest.NewRequest(
		http.MethodGet,
		"/api/deployment-tokens?serviceId=sample-app",
		nil,
	)
	listRequest.AddCookie(cookie)
	listRecorder := perform(fixture.app.server, listRequest)
	if listRecorder.Code != http.StatusOK {
		t.Fatalf("list tokens status = %d, body = %s", listRecorder.Code, listRecorder.Body.String())
	}
	if strings.Contains(listRecorder.Body.String(), created.Value) {
		t.Fatal("token list exposed the raw deployment token")
	}

	uploadRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/agent/deployments",
		bytes.NewReader(fixture.packageBytes),
	)
	uploadRequest.Header.Set("Authorization", "Bearer "+created.Value)
	uploadRequest.Header.Set("X-SuperWisdom-Service-ID", "sample-app")
	uploadRequest.Header.Set("X-SuperWisdom-Package-SHA256", fixture.packageHash)
	uploadRequest.Header.Set("Content-Type", "application/zip")
	uploadRecorder := perform(fixture.app.server, uploadRequest)
	if uploadRecorder.Code != http.StatusCreated {
		t.Fatalf("upload status = %d, body = %s", uploadRecorder.Code, uploadRecorder.Body.String())
	}
	var job deploy.Job
	decodeResponse(t, uploadRecorder, &job)
	if job.Status != deploy.StatusUploaded || job.ServiceID != "sample-app" {
		t.Fatalf("uploaded job = %#v", job)
	}
	if got := uploadRecorder.Header().Get("Location"); got != "/api/agent/deployments/"+job.ID {
		t.Fatalf("upload Location = %q", got)
	}

	agentGet := httptest.NewRequest(http.MethodGet, "/api/agent/deployments/"+job.ID, nil)
	agentGet.Header.Set("Authorization", "Bearer "+created.Value)
	agentGet.Header.Set("X-SuperWisdom-Service-ID", "sample-app")
	agentRecorder := perform(fixture.app.server, agentGet)
	if agentRecorder.Code != http.StatusOK {
		t.Fatalf("agent get status = %d, body = %s", agentRecorder.Code, agentRecorder.Body.String())
	}

	servicesRecorder := perform(fixture.app.server, httptest.NewRequest(http.MethodGet, "/api/services", nil))
	if servicesRecorder.Code != http.StatusOK {
		t.Fatalf("services status = %d", servicesRecorder.Code)
	}
	servicesBody := servicesRecorder.Body.String()
	for _, forbidden := range []string{"installRoot", "packageSha256", `"release"`, "SuperWisdomApps"} {
		if strings.Contains(servicesBody, forbidden) {
			t.Fatalf("public services response contains %q: %s", forbidden, servicesBody)
		}
	}

	staleApprove := deploymentJSONRequest(
		http.MethodPost,
		"/api/deployments/"+job.ID+"/approve",
		map[string]string{
			"serviceId":     "sample-app",
			"packageSha256": strings.Repeat("0", 64),
		},
	)
	staleApprove.AddCookie(cookie)
	staleRecorder := perform(fixture.app.server, staleApprove)
	if staleRecorder.Code != http.StatusConflict {
		t.Fatalf("stale approve status = %d, body = %s", staleRecorder.Code, staleRecorder.Body.String())
	}

	rejectRequest := deploymentJSONRequest(
		http.MethodPost,
		"/api/deployments/"+job.ID+"/reject",
		map[string]string{"reason": "test rejection"},
	)
	rejectRequest.AddCookie(cookie)
	rejectRecorder := perform(fixture.app.server, rejectRequest)
	if rejectRecorder.Code != http.StatusOK {
		t.Fatalf("reject status = %d, body = %s", rejectRecorder.Code, rejectRecorder.Body.String())
	}
	decodeResponse(t, rejectRecorder, &job)
	if job.Status != deploy.StatusRejected {
		t.Fatalf("rejected job status = %q", job.Status)
	}

	revokeRequest := httptest.NewRequest(
		http.MethodDelete,
		"/api/deployment-tokens/"+created.ID,
		nil,
	)
	revokeRequest.AddCookie(cookie)
	revokeRequest.Header.Set("X-SuperWisdom-CSRF", "1")
	revokeRecorder := perform(fixture.app.server, revokeRequest)
	if revokeRecorder.Code != http.StatusOK {
		t.Fatalf("revoke status = %d, body = %s", revokeRecorder.Code, revokeRecorder.Body.String())
	}
	if _, err := fixture.deployment.AuthenticateToken(created.Value, "sample-app"); err == nil {
		t.Fatal("revoked token still authenticates")
	}
}

func TestDeploymentEndpointsRequireAuthAndCSRF(t *testing.T) {
	fixture := newDeploymentTestApp(t)
	cookie := login(t, fixture.app)

	if recorder := perform(fixture.app.server, httptest.NewRequest(http.MethodGet, "/api/deployments", nil)); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list status = %d", recorder.Code)
	}
	missingCSRF := deploymentJSONRequest(http.MethodPost, "/api/deployment-tokens", map[string]string{
		"serviceId": "sample-app",
	})
	missingCSRF.AddCookie(cookie)
	missingCSRF.Header.Del("X-SuperWisdom-CSRF")
	if recorder := perform(fixture.app.server, missingCSRF); recorder.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d", recorder.Code)
	}

	upload := httptest.NewRequest(http.MethodPost, "/api/agent/deployments", bytes.NewReader(fixture.packageBytes))
	upload.Header.Set("X-SuperWisdom-Service-ID", "sample-app")
	upload.Header.Set("X-SuperWisdom-Package-SHA256", fixture.packageHash)
	upload.Header.Set("Content-Type", "application/zip")
	if recorder := perform(fixture.app.server, upload); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated upload status = %d", recorder.Code)
	}

	agentGet := httptest.NewRequest(http.MethodGet, "/api/agent/deployments/dep-missing", nil)
	agentGet.Header.Set("X-SuperWisdom-Service-ID", "sample-app")
	if recorder := perform(fixture.app.server, agentGet); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated agent get status = %d", recorder.Code)
	}
}

func deploymentJSONRequest(method, target string, value any) *http.Request {
	data, _ := json.Marshal(value)
	request := httptest.NewRequest(method, target, bytes.NewReader(data))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	return request
}
