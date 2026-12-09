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
	"github.com/wisdomLei/superwisdom-panel/internal/management"
)

type cleanupTestApp struct {
	app         *testApp
	management  *fakeManagement
	deployment  *deploy.Manager
	installRoot string
}

func newCleanupTestApp(t *testing.T) cleanupTestApp {
	t.Helper()
	root := t.TempDir()
	servicesDir := filepath.Join(root, "services.d")
	deployRoot := filepath.Join(root, "SuperWisdomApps")
	for _, directory := range []string{servicesDir, deployRoot} {
		if err := os.MkdirAll(directory, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(servicesDir, "sample-app.json"), []byte(testManifest()), 0o600); err != nil {
		t.Fatal(err)
	}
	winsw := filepath.Join(root, "winsw.exe")
	if err := os.WriteFile(winsw, []byte("fake winsw"), 0o600); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(root, "audit", "actions.jsonl")
	auditLogger, err := audit.Open(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = auditLogger.Close() })

	controlManager := &fakeManager{status: control.Status{
		State: "stopped", Available: true, Missing: true,
	}}
	deploymentManager, err := deploy.New(deploy.Options{
		ServicesDir:       servicesDir,
		DeployRoot:        deployRoot,
		ManagedRoots:      []string{root},
		ProtectedServices: []string{"SuperWisdom.Nginx"},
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
		t.Fatal(err)
	}
	installRoot := filepath.Join(deployRoot, "sample-app")
	managementFake := &fakeManagement{
		info: management.Info{
			ID:        "sample-app",
			Directory: installRoot,
			Target:    "SuperWisdom.Sample",
		},
		logPlan: management.LogCleanupPlan{
			Declared: true,
			Files: []management.LogFile{
				{Path: "service.err.log", Size: 20, ModifiedAt: time.Now()},
			},
			TotalBytes: 20,
		},
		logResult: management.LogCleanupResult{Requested: 1, Cleared: 1, BytesFreed: 20},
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
		Management: managementFake,
		Deployment: deploymentManager,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return cleanupTestApp{
		app: &testApp{
			server:    server,
			manager:   controlManager,
			auth:      authManager,
			auditPath: auditPath,
		},
		management:  managementFake,
		deployment:  deploymentManager,
		installRoot: installRoot,
	}
}

func cleanupBackup(t *testing.T, root, name string, modified time.Time) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "data.bin"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	return path
}

func cleanupApplyRequest(t *testing.T, serviceID string, operations []string, keep int) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"confirmId":  serviceID,
		"backupKeep": keep,
		"operations": operations,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/services/sample-app/cleanup", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	return request
}

func TestCleanupPreviewRequiresAuth(t *testing.T) {
	fixture := newCleanupTestApp(t)
	recorder := perform(fixture.app.server, httptest.NewRequest(http.MethodGet, "/api/services/sample-app/cleanup", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestCleanupApplyRequiresCSRF(t *testing.T) {
	fixture := newCleanupTestApp(t)
	cookie := login(t, fixture.app)
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/services/sample-app/cleanup",
		strings.NewReader(`{"confirmId":"sample-app","backupKeep":2,"operations":["logs"]}`),
	)
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(cookie)
	recorder := perform(fixture.app.server, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestCleanupApplyRejectsTypedIDMismatch(t *testing.T) {
	fixture := newCleanupTestApp(t)
	cookie := login(t, fixture.app)
	request := cleanupApplyRequest(t, "wrong-id", []string{"logs"}, 2)
	request.AddCookie(cookie)
	recorder := perform(fixture.app.server, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestCleanupApplyRejectsUnfinishedUninstallOperation(t *testing.T) {
	fixture := newCleanupTestApp(t)
	fixture.management.info.Operation = &management.OperationInfo{State: management.OperationAttempted}
	cookie := login(t, fixture.app)
	request := cleanupApplyRequest(t, "sample-app", []string{"logs"}, 2)
	request.AddCookie(cookie)
	recorder := perform(fixture.app.server, request)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fixture.management.cleanupLogsCalls != 0 {
		t.Fatal("logs were cleaned while an uninstall operation was unfinished")
	}
}

func TestCleanupPreviewAndApplyBackupsAndLogs(t *testing.T) {
	fixture := newCleanupTestApp(t)
	backupsRoot := filepath.Join(fixture.installRoot, "backups")
	base := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	oldest := cleanupBackup(t, backupsRoot, "20261120T070000Z-dep-a", base)
	cleanupBackup(t, backupsRoot, "20261120T080000Z-dep-b", base.Add(time.Hour))
	cleanupBackup(t, backupsRoot, "20261120T090000Z-dep-c", base.Add(2*time.Hour))
	cookie := login(t, fixture.app)

	previewRequest := httptest.NewRequest(http.MethodGet, "/api/services/sample-app/cleanup?backupKeep=2", nil)
	previewRequest.AddCookie(cookie)
	previewRecorder := perform(fixture.app.server, previewRequest)
	if previewRecorder.Code != http.StatusOK {
		t.Fatalf("preview status = %d, body = %s", previewRecorder.Code, previewRecorder.Body.String())
	}
	var preview cleanupPreviewResponse
	decodeResponse(t, previewRecorder, &preview)
	if !preview.Backups.Applicable || preview.Backups.EligibleCount != 1 {
		t.Fatalf("preview = %#v", preview)
	}

	applyRequest := cleanupApplyRequest(t, "sample-app", []string{"backups", "logs"}, 2)
	applyRequest.AddCookie(cookie)
	applyRecorder := perform(fixture.app.server, applyRequest)
	if applyRecorder.Code != http.StatusOK {
		t.Fatalf("apply status = %d, body = %s", applyRecorder.Code, applyRecorder.Body.String())
	}
	var result cleanupResultResponse
	decodeResponse(t, applyRecorder, &result)
	if result.State != "succeeded" {
		t.Fatalf("result = %#v", result)
	}
	if _, err := os.Stat(oldest); !os.IsNotExist(err) {
		t.Fatalf("old backup still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(backupsRoot, "20261120T090000Z-dep-c")); err != nil {
		t.Fatalf("kept backup was removed: %v", err)
	}
	if fixture.management.cleanupLogsCalls != 1 {
		t.Fatal("log cleanup was not invoked")
	}
	auditData, err := os.ReadFile(fixture.app.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(auditData), `"service-cleanup"`) {
		t.Fatal("cleanup audit event missing")
	}
}
