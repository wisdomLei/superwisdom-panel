package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/auth"
	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/health"
	"github.com/wisdomLei/superwisdom-panel/internal/management"
)

func testManifest() string {
	directory := "/srv/sample-app"
	if runtime.GOOS == "windows" {
		directory = `D:\sample-app`
	}
	payload := map[string]any{
		"schemaVersion": 2,
		"id":            "sample-app",
		"name":          "Sample App",
		"description":   "Private family photos",
		"homepage":      "https://sample.panel.example.com",
		"tags":          []string{"photos"},
		"control": map[string]any{
			"type":    "service",
			"actions": []string{"start", "restart"},
			"windows": map[string]any{"service": "SuperWisdom.SampleApp"},
			"linux":   map[string]any{"unit": "superwisdom-sample-app.service"},
		},
		"management": map[string]any{
			"directory": directory,
			"uninstall": map[string]any{"mode": "quarantine"},
		},
		"runtime": map[string]any{"port": 32683},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return string(data)
}

type executeCall struct {
	Service string
	Action  control.Action
}

type fakeManager struct {
	status     control.Status
	executeErr error
	calls      []executeCall
}

func (m *fakeManager) Available() bool {
	return true
}

func (m *fakeManager) Status(_ context.Context, _ string) control.Status {
	return m.status
}

func (m *fakeManager) Execute(_ context.Context, service string, action control.Action, _ time.Duration) (control.Status, error) {
	m.calls = append(m.calls, executeCall{Service: service, Action: action})
	if m.executeErr != nil {
		return m.status, m.executeErr
	}
	return m.status, nil
}

func (m *fakeManager) Delete(_ context.Context, _ string) error {
	return nil
}

type fakeManagement struct {
	info             management.Info
	infoErr          error
	logsPage         management.LogsPage
	logsErr          error
	logPlan          management.LogCleanupPlan
	logPlanErr       error
	logResult        management.LogCleanupResult
	logResultErr     error
	cleanupLogsCalls int
	result           management.Result
	uninstallErr     error
	retired          []management.RetiredService
	retiredErr       error
	retiredItem      management.RetiredService
	retiredInfoErr   error
	deletionJob      management.RetiredDeletionJob
	deletionErr      error
	infoID           string
	infoRefresh      bool
	logsID           string
	logsFile         string
	logsCalls        int
	uninstallID      string
	retiredInfoKey   string
	deletionID       string
	request          management.UninstallRequest
	deleteRequest    management.RetiredDeleteRequest
	actor            string
	remoteIP         string
	uninstallCalls   int
	deleteCalls      int
}

func (m *fakeManagement) Info(_ context.Context, id string, refreshSize bool) (management.Info, error) {
	m.infoID = id
	m.infoRefresh = refreshSize
	return m.info, m.infoErr
}

func (m *fakeManagement) Logs(_ context.Context, id, file string) (management.LogsPage, error) {
	m.logsCalls++
	m.logsID = id
	m.logsFile = file
	return m.logsPage, m.logsErr
}

func (m *fakeManagement) PlanLogCleanup(_ context.Context, id string) (management.LogCleanupPlan, error) {
	m.logsID = id
	return m.logPlan, m.logPlanErr
}

func (m *fakeManagement) CleanupLogs(_ context.Context, id string) (management.LogCleanupResult, error) {
	m.cleanupLogsCalls++
	m.logsID = id
	return m.logResult, m.logResultErr
}

func (m *fakeManagement) Uninstall(
	_ context.Context,
	id string,
	request management.UninstallRequest,
	actor string,
	remoteIP string,
) (management.Result, error) {
	m.uninstallCalls++
	m.uninstallID = id
	m.request = request
	m.actor = actor
	m.remoteIP = remoteIP
	return m.result, m.uninstallErr
}

func (m *fakeManagement) Retired(_ context.Context) ([]management.RetiredService, error) {
	return m.retired, m.retiredErr
}

func (m *fakeManagement) RetiredInfo(_ context.Context, key string) (management.RetiredService, error) {
	m.retiredInfoKey = key
	return m.retiredItem, m.retiredInfoErr
}

func (m *fakeManagement) StartRetiredDelete(
	_ context.Context,
	key string,
	request management.RetiredDeleteRequest,
	actor string,
	remoteIP string,
) (management.RetiredDeletionJob, error) {
	m.deleteCalls++
	m.retiredInfoKey = key
	m.deleteRequest = request
	m.actor = actor
	m.remoteIP = remoteIP
	return m.deletionJob, m.deletionErr
}

func (m *fakeManagement) RetiredDeletion(_ context.Context, jobID string) (management.RetiredDeletionJob, error) {
	m.deletionID = jobID
	return m.deletionJob, m.deletionErr
}

type testApp struct {
	server    *Server
	manager   *fakeManager
	auth      *auth.Manager
	auditPath string
}

func newTestApp(t *testing.T, controlEnabled bool) *testApp {
	t.Helper()
	root := t.TempDir()
	servicesDir := filepath.Join(root, "services.d")
	if err := os.MkdirAll(servicesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(servicesDir, "sample-app.json"), []byte(testManifest()), 0o600); err != nil {
		t.Fatal(err)
	}

	auditPath := filepath.Join(root, "audit", "actions.jsonl")
	auditLogger, err := audit.Open(auditPath)
	if err != nil {
		t.Fatalf("open audit log: %v", err)
	}
	t.Cleanup(func() { _ = auditLogger.Close() })

	manager := &fakeManager{status: control.Status{
		State:     "running",
		PID:       4242,
		Available: true,
	}}
	authManager := auth.New("admin", "secret", time.Hour)
	catalog := NewCatalog(CatalogOptions{
		ServicesDir:    servicesDir,
		ControlEnabled: controlEnabled,
		Checker:        health.New(200*time.Millisecond, false),
		Manager:        manager,
		CacheTTL:       time.Millisecond,
	})
	app, err := New(Options{
		Catalog: catalog,
		Auth:    authManager,
		Audit:   auditLogger,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return &testApp{
		server:    app,
		manager:   manager,
		auth:      authManager,
		auditPath: auditPath,
	}
}

func TestReadOnlyAPIs(t *testing.T) {
	app := newTestApp(t, true)

	sessionRecorder := perform(app.server, httptest.NewRequest(http.MethodGet, "/api/session", nil))
	if sessionRecorder.Code != http.StatusOK {
		t.Fatalf("session status = %d, body = %s", sessionRecorder.Code, sessionRecorder.Body.String())
	}
	var session sessionResponse
	decodeResponse(t, sessionRecorder, &session)
	if !session.CanLogin || !session.ControlEnabled || session.Authenticated {
		t.Fatalf("session = %#v", session)
	}

	servicesRecorder := perform(app.server, httptest.NewRequest(http.MethodGet, "/api/services", nil))
	if servicesRecorder.Code != http.StatusOK {
		t.Fatalf("services status = %d, body = %s", servicesRecorder.Code, servicesRecorder.Body.String())
	}
	var snapshot Snapshot
	decodeResponse(t, servicesRecorder, &snapshot)
	if snapshot.Summary.Total != 1 || snapshot.Summary.Managed != 1 || snapshot.Summary.Running != 1 {
		t.Fatalf("summary = %#v", snapshot.Summary)
	}
	if len(snapshot.Services) != 1 || snapshot.Services[0].Control.State != "running" {
		t.Fatalf("services = %#v", snapshot.Services)
	}
	body := servicesRecorder.Body.String()
	for _, leaked := range []string{
		`D:\\sample-app`,
		`/srv/sample-app`,
		`"management"`,
		`_superwisdom-retired`,
		`retired.d`,
		`retired-delete`,
		`"deletion"`,
	} {
		if strings.Contains(body, leaked) {
			t.Fatalf("public services response leaked %q: %s", leaked, body)
		}
	}

	indexRecorder := perform(app.server, httptest.NewRequest(http.MethodGet, "/", nil))
	if indexRecorder.Code != http.StatusOK {
		t.Fatalf("index status = %d", indexRecorder.Code)
	}
	if got := indexRecorder.Header().Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
		t.Fatalf("Content-Security-Policy = %q", got)
	}
	if got := indexRecorder.Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("Strict-Transport-Security over plain HTTP = %q", got)
	}

	themeRecorder := perform(app.server, httptest.NewRequest(http.MethodGet, "/assets/theme.js", nil))
	if themeRecorder.Code != http.StatusOK {
		t.Fatalf("theme asset status = %d", themeRecorder.Code)
	}
	if got := themeRecorder.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Fatalf("theme asset Content-Type = %q", got)
	}
	if !strings.Contains(themeRecorder.Body.String(), "prefers-color-scheme") {
		t.Fatal("theme asset does not follow the system color scheme")
	}
}

func TestLoginValidation(t *testing.T) {
	app := newTestApp(t, true)

	noCSRF := loginRequestFor("/api/login", "admin", "secret")
	noCSRF.Header.Del("X-SuperWisdom-CSRF")
	if recorder := perform(app.server, noCSRF); recorder.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d", recorder.Code)
	}

	wrongContentType := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{}`))
	wrongContentType.Header.Set("Content-Type", "text/plain")
	wrongContentType.Header.Set("X-SuperWisdom-CSRF", "1")
	if recorder := perform(app.server, wrongContentType); recorder.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type status = %d", recorder.Code)
	}

	badCredentials := loginRequestFor("/api/login", "admin", "wrong")
	if recorder := perform(app.server, badCredentials); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("bad credentials status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestServiceAction(t *testing.T) {
	app := newTestApp(t, true)
	cookie := login(t, app)

	request := httptest.NewRequest(http.MethodPost, "/api/services/sample-app/actions/start", nil)
	request.AddCookie(cookie)
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	request.RemoteAddr = "192.0.2.50:54321"
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("action status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if len(app.manager.calls) != 1 || app.manager.calls[0].Action != control.ActionStart {
		t.Fatalf("manager calls = %#v", app.manager.calls)
	}

	events := readAuditEvents(t, app.auditPath)
	if len(events) != 2 {
		t.Fatalf("audit events = %#v", events)
	}
	if events[0].Result != "attempted" || events[1].Result != "succeeded" {
		t.Fatalf("audit results = %q, %q", events[0].Result, events[1].Result)
	}
	if events[0].Actor != "admin" || events[0].RemoteIP != "192.0.2.50" {
		t.Fatalf("audit actor/remote = %#v", events[0])
	}

	request = httptest.NewRequest(http.MethodPost, "/api/services/sample-app/actions/stop", nil)
	request.AddCookie(cookie)
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	if recorder := perform(app.server, request); recorder.Code != http.StatusForbidden {
		t.Fatalf("unauthorized action status = %d", recorder.Code)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/services/sample-app/actions/explode", nil)
	request.AddCookie(cookie)
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	if recorder := perform(app.server, request); recorder.Code != http.StatusBadRequest {
		t.Fatalf("invalid action status = %d", recorder.Code)
	}
	if len(app.manager.calls) != 1 {
		t.Fatalf("unexpected manager calls = %#v", app.manager.calls)
	}
}

func TestServiceActionRequiresAuthentication(t *testing.T) {
	app := newTestApp(t, true)
	request := httptest.NewRequest(http.MethodPost, "/api/services/sample-app/actions/start", nil)
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if len(app.manager.calls) != 0 {
		t.Fatalf("manager calls = %#v", app.manager.calls)
	}
}

func TestControlDisabled(t *testing.T) {
	app := newTestApp(t, false)
	cookie := login(t, app)
	request := httptest.NewRequest(http.MethodPost, "/api/services/sample-app/actions/start", nil)
	request.AddCookie(cookie)
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if len(app.manager.calls) != 0 {
		t.Fatalf("manager calls = %#v", app.manager.calls)
	}
}

func TestManagementEndpointsRequireAuthentication(t *testing.T) {
	app := newTestApp(t, true)
	managementService := &fakeManagement{}
	app.server.management = managementService

	infoRequest := httptest.NewRequest(http.MethodGet, "/api/services/sample-app/management", nil)
	if recorder := perform(app.server, infoRequest); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("management info status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	logsRequest := httptest.NewRequest(http.MethodGet, "/api/services/sample-app/logs", nil)
	if recorder := perform(app.server, logsRequest); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("logs status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.logsCalls != 0 {
		t.Fatalf("logs calls = %d", managementService.logsCalls)
	}

	uninstallRequest := uninstallRequestFor(management.UninstallRequest{
		ConfirmID: "sample-app",
		Directory: `D:\sample-app`,
		Target:    "SuperWisdom.SampleApp",
	})
	if recorder := perform(app.server, uninstallRequest); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("uninstall status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.uninstallCalls != 0 {
		t.Fatalf("uninstall calls = %d", managementService.uninstallCalls)
	}
}

func TestServiceManagementInfo(t *testing.T) {
	app := newTestApp(t, true)
	managementService := &fakeManagement{
		info: management.Info{
			ID:                   "sample-app",
			Directory:            `D:\sample-app`,
			DirectoryExists:      true,
			DirectoryIsDirectory: true,
			Size:                 management.SizeInfo{Status: "unavailable"},
			Target:               "SuperWisdom.SampleApp",
			Uninstall: management.UninstallInfo{
				Declared:  true,
				Mode:      "quarantine",
				Available: true,
			},
		},
	}
	app.server.management = managementService
	cookie := login(t, app)

	request := httptest.NewRequest(http.MethodGet, "/api/services/sample-app/management", nil)
	request.AddCookie(cookie)
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var info management.Info
	decodeResponse(t, recorder, &info)
	if managementService.infoID != "sample-app" || info.Directory != `D:\sample-app` {
		t.Fatalf("info id/path = %q/%q", managementService.infoID, info.Directory)
	}
	if managementService.infoRefresh {
		t.Fatal("refreshSize unexpectedly enabled")
	}

	refreshRequest := httptest.NewRequest(http.MethodGet, "/api/services/sample-app/management?refreshSize=1", nil)
	refreshRequest.AddCookie(cookie)
	refreshRecorder := perform(app.server, refreshRequest)
	if refreshRecorder.Code != http.StatusOK {
		t.Fatalf("refresh status = %d, body = %s", refreshRecorder.Code, refreshRecorder.Body.String())
	}
	if !managementService.infoRefresh {
		t.Fatal("refreshSize query was not forwarded")
	}
}

func TestServiceLogs(t *testing.T) {
	app := newTestApp(t, true)
	modified := time.Date(2026, 11, 20, 15, 9, 0, 0, time.UTC)
	managementService := &fakeManagement{
		logsPage: management.LogsPage{
			ID: "sample-app",
			Files: []management.LogFile{
				{Path: "winsw/superwisdom-sample-app-service.err.log", Size: 349908, ModifiedAt: modified},
			},
			Selected:  "winsw/superwisdom-sample-app-service.err.log",
			Content:   "last line\n",
			Truncated: true,
		},
	}
	app.server.management = managementService
	cookie := login(t, app)

	request := httptest.NewRequest(
		http.MethodGet,
		"/api/services/sample-app/logs?file=winsw%2Fsuperwisdom-sample-app-service.err.log",
		nil,
	)
	request.AddCookie(cookie)
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.logsID != "sample-app" ||
		managementService.logsFile != "winsw/superwisdom-sample-app-service.err.log" {
		t.Fatalf("logs call = id:%q file:%q", managementService.logsID, managementService.logsFile)
	}
	var page management.LogsPage
	decodeResponse(t, recorder, &page)
	if page.Selected != "winsw/superwisdom-sample-app-service.err.log" ||
		page.Content != "last line\n" ||
		!page.Truncated ||
		len(page.Files) != 1 {
		t.Fatalf("page = %#v", page)
	}
}

func TestServiceLogsErrorCodes(t *testing.T) {
	tests := []struct {
		code       string
		wantStatus int
	}{
		{code: "logs_not_configured", wantStatus: http.StatusNotFound},
		{code: "unsafe_log_path", wantStatus: http.StatusBadRequest},
		{code: "logs_unavailable", wantStatus: http.StatusInternalServerError},
	}
	for _, test := range tests {
		t.Run(test.code, func(t *testing.T) {
			app := newTestApp(t, true)
			app.server.management = &fakeManagement{logsErr: &management.Error{
				Code:    test.code,
				Message: "safe message",
			}}
			cookie := login(t, app)
			request := httptest.NewRequest(http.MethodGet, "/api/services/sample-app/logs", nil)
			request.AddCookie(cookie)
			recorder := perform(app.server, request)
			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", recorder.Code, test.wantStatus, recorder.Body.String())
			}
			var response errorResponse
			decodeResponse(t, recorder, &response)
			if response.Code != test.code {
				t.Fatalf("code = %q, want %q", response.Code, test.code)
			}
		})
	}
}

func TestUninstallService(t *testing.T) {
	app := newTestApp(t, true)
	operation := &management.OperationInfo{
		State:          management.OperationCompleted,
		QuarantinePath: `D:\_superwisdom-retired\sample-app-20261120T000000Z`,
		Steps: []management.StepResult{
			{Name: management.StepStop, Status: management.StepSucceeded},
			{Name: management.StepMove, Status: management.StepSucceeded},
			{Name: management.StepDelete, Status: management.StepSucceeded},
			{Name: management.StepArchive, Status: management.StepSucceeded},
		},
	}
	managementService := &fakeManagement{
		result: management.Result{
			ID:             "sample-app",
			State:          management.OperationCompleted,
			Message:        "服务已卸载，项目目录已完整移入隔离区",
			QuarantinePath: operation.QuarantinePath,
			Steps:          operation.Steps,
		},
	}
	app.server.management = managementService
	cookie := login(t, app)

	payload := management.UninstallRequest{
		ConfirmID: "sample-app",
		Directory: `D:\sample-app`,
		Target:    "SuperWisdom.SampleApp",
	}
	request := uninstallRequestFor(payload)
	request.AddCookie(cookie)
	request.RemoteAddr = "192.0.2.50:54321"
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.uninstallID != "sample-app" ||
		managementService.request != payload ||
		managementService.actor != "admin" ||
		managementService.remoteIP != "192.0.2.50" {
		t.Fatalf(
			"uninstall call = id:%q request:%#v actor:%q remote:%q",
			managementService.uninstallID,
			managementService.request,
			managementService.actor,
			managementService.remoteIP,
		)
	}
	var result management.Result
	decodeResponse(t, recorder, &result)
	if result.State != management.OperationCompleted || result.QuarantinePath != operation.QuarantinePath {
		t.Fatalf("result = %#v", result)
	}
}

func TestUninstallRequiresCSRF(t *testing.T) {
	app := newTestApp(t, true)
	managementService := &fakeManagement{}
	app.server.management = managementService
	cookie := login(t, app)

	request := uninstallRequestFor(management.UninstallRequest{
		ConfirmID: "sample-app",
		Directory: `D:\sample-app`,
		Target:    "SuperWisdom.SampleApp",
	})
	request.AddCookie(cookie)
	request.Header.Del("X-SuperWisdom-CSRF")
	if recorder := perform(app.server, request); recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.uninstallCalls != 0 {
		t.Fatalf("uninstall calls = %d", managementService.uninstallCalls)
	}
}

func TestUninstallControlDisabled(t *testing.T) {
	app := newTestApp(t, false)
	managementService := &fakeManagement{}
	app.server.management = managementService
	cookie := login(t, app)

	request := uninstallRequestFor(management.UninstallRequest{
		ConfirmID: "sample-app",
		Directory: `D:\sample-app`,
		Target:    "SuperWisdom.SampleApp",
	})
	request.AddCookie(cookie)
	if recorder := perform(app.server, request); recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.uninstallCalls != 0 {
		t.Fatalf("uninstall calls = %d", managementService.uninstallCalls)
	}
}

func TestManagementUnavailable(t *testing.T) {
	app := newTestApp(t, true)
	cookie := login(t, app)

	infoRequest := httptest.NewRequest(http.MethodGet, "/api/services/sample-app/management", nil)
	infoRequest.AddCookie(cookie)
	if recorder := perform(app.server, infoRequest); recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("info status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	uninstallRequest := uninstallRequestFor(management.UninstallRequest{
		ConfirmID: "sample-app",
		Directory: `D:\sample-app`,
		Target:    "SuperWisdom.SampleApp",
	})
	uninstallRequest.AddCookie(cookie)
	if recorder := perform(app.server, uninstallRequest); recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("uninstall status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestManagementErrorKeepsOperation(t *testing.T) {
	app := newTestApp(t, true)
	managementService := &fakeManagement{
		uninstallErr: &management.Error{
			Code:    "archive_failed",
			Message: "归档清单失败",
			Operation: &management.OperationInfo{
				State:          management.OperationPartial,
				QuarantinePath: `D:\_superwisdom-retired\sample-app-20261120T000000Z`,
				CanResume:      true,
				Steps: []management.StepResult{
					{Name: management.StepStop, Status: management.StepSucceeded},
					{Name: management.StepMove, Status: management.StepSucceeded},
					{Name: management.StepDelete, Status: management.StepSucceeded},
					{Name: management.StepArchive, Status: management.StepFailed},
				},
			},
		},
	}
	app.server.management = managementService
	cookie := login(t, app)

	request := uninstallRequestFor(management.UninstallRequest{
		ConfirmID: "sample-app",
		Directory: `D:\sample-app`,
		Target:    "SuperWisdom.SampleApp",
	})
	request.AddCookie(cookie)
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response errorResponse
	decodeResponse(t, recorder, &response)
	if response.Code != "archive_failed" || response.Operation == nil || !response.Operation.CanResume {
		t.Fatalf("error response = %#v", response)
	}
	if len(response.Operation.Steps) != 4 ||
		response.Operation.Steps[3].Status != management.StepFailed {
		t.Fatalf("operation steps = %#v", response.Operation.Steps)
	}
}

func TestRetiredEndpointsRequireAuthentication(t *testing.T) {
	app := newTestApp(t, true)
	app.server.management = &fakeManagement{}

	for _, target := range []string{
		"/api/retired-services",
		"/api/retired-services/sample-app-20261120T000000Z",
		"/api/retired-deletions/retired-delete-test",
	} {
		request := httptest.NewRequest(http.MethodGet, target, nil)
		if recorder := perform(app.server, request); recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, body = %s", target, recorder.Code, recorder.Body.String())
		}
	}

	request := retiredDeleteRequestFor(
		"sample-app-20261120T000000Z",
		management.RetiredDeleteRequest{},
	)
	if recorder := perform(app.server, request); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("delete status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestRetiredServiceListAndInfo(t *testing.T) {
	app := newTestApp(t, true)
	updatedAt := time.Date(2026, 11, 20, 15, 10, 38, 0, time.UTC)
	item := management.RetiredService{
		Key:                "retired-key-a",
		ID:                 "sample-app",
		ServiceName:        "Sample App",
		QuarantinePath:     `D:\_superwisdom-retired\retired-key-a`,
		ArchivePath:        `C:\ProgramData\SuperWisdom\retired.d\retired-key-a.json`,
		OperationUpdatedAt: updatedAt,
		CanDelete:          true,
	}
	managementService := &fakeManagement{
		retired:     []management.RetiredService{item},
		retiredItem: item,
	}
	app.server.management = managementService
	cookie := login(t, app)

	listRequest := httptest.NewRequest(http.MethodGet, "/api/retired-services", nil)
	listRequest.AddCookie(cookie)
	listRecorder := perform(app.server, listRequest)
	if listRecorder.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", listRecorder.Code, listRecorder.Body.String())
	}
	var list []management.RetiredService
	decodeResponse(t, listRecorder, &list)
	if len(list) != 1 || list[0].Key != item.Key {
		t.Fatalf("retired list = %#v", list)
	}

	infoRequest := httptest.NewRequest(
		http.MethodGet,
		"/api/retired-services/"+item.Key,
		nil,
	)
	infoRequest.AddCookie(cookie)
	infoRecorder := perform(app.server, infoRequest)
	if infoRecorder.Code != http.StatusOK {
		t.Fatalf("info status = %d, body = %s", infoRecorder.Code, infoRecorder.Body.String())
	}
	if managementService.retiredInfoKey != item.Key {
		t.Fatalf("retired info key = %q", managementService.retiredInfoKey)
	}
}

func TestDeleteRetiredServiceStartsJob(t *testing.T) {
	app := newTestApp(t, true)
	job := management.RetiredDeletionJob{
		ID:          "retired-delete-20261120T151100-test",
		Key:         "retired-key-a",
		ServiceID:   "sample-app",
		ServiceName: "Sample App",
		State:       management.RetiredDeleteQueued,
		Steps: []management.StepResult{
			{Name: management.RetiredDeleteStepRecord, Status: management.StepSucceeded},
			{Name: management.RetiredDeleteStepPreflight, Status: management.StepPending},
		},
	}
	managementService := &fakeManagement{deletionJob: job}
	app.server.management = managementService
	cookie := login(t, app)

	payload := management.RetiredDeleteRequest{
		ConfirmID:          "sample-app",
		QuarantinePath:     `D:\_superwisdom-retired\retired-key-a`,
		ArchivePath:        `C:\ProgramData\SuperWisdom\retired.d\retired-key-a.json`,
		OperationUpdatedAt: time.Date(2026, 11, 20, 15, 10, 38, 0, time.UTC),
	}
	request := retiredDeleteRequestFor(job.Key, payload)
	request.AddCookie(cookie)
	request.RemoteAddr = "192.0.2.50:54321"
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.deleteCalls != 1 ||
		managementService.retiredInfoKey != job.Key ||
		managementService.deleteRequest != payload ||
		managementService.actor != "admin" ||
		managementService.remoteIP != "192.0.2.50" {
		t.Fatalf(
			"delete call = calls:%d key:%q request:%#v actor:%q remote:%q",
			managementService.deleteCalls,
			managementService.retiredInfoKey,
			managementService.deleteRequest,
			managementService.actor,
			managementService.remoteIP,
		)
	}
	var result management.RetiredDeletionJob
	decodeResponse(t, recorder, &result)
	if result.ID != job.ID || result.State != management.RetiredDeleteQueued {
		t.Fatalf("deletion result = %#v", result)
	}
}

func TestDeleteRetiredServiceRequiresCSRFAndControl(t *testing.T) {
	app := newTestApp(t, true)
	managementService := &fakeManagement{}
	app.server.management = managementService
	cookie := login(t, app)
	payload := management.RetiredDeleteRequest{ConfirmID: "sample-app"}

	request := retiredDeleteRequestFor("retired-key-a", payload)
	request.AddCookie(cookie)
	request.Header.Del("X-SuperWisdom-CSRF")
	if recorder := perform(app.server, request); recorder.Code != http.StatusForbidden {
		t.Fatalf("csrf status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	readOnly := newTestApp(t, false)
	readOnly.server.management = managementService
	readOnlyCookie := login(t, readOnly)
	request = retiredDeleteRequestFor("retired-key-a", payload)
	request.AddCookie(readOnlyCookie)
	if recorder := perform(readOnly.server, request); recorder.Code != http.StatusForbidden {
		t.Fatalf("control status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.deleteCalls != 0 {
		t.Fatalf("delete calls = %d", managementService.deleteCalls)
	}
}

func TestDeleteRetiredServiceRequiresJSON(t *testing.T) {
	app := newTestApp(t, true)
	managementService := &fakeManagement{}
	app.server.management = managementService
	cookie := login(t, app)

	for _, test := range []struct {
		name        string
		contentType string
		body        string
		status      int
	}{
		{
			name:        "wrong content type",
			contentType: "text/plain",
			body:        `{}`,
			status:      http.StatusUnsupportedMediaType,
		},
		{
			name:        "invalid json",
			contentType: "application/json",
			body:        `{`,
			status:      http.StatusBadRequest,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(
				http.MethodPost,
				"/api/retired-services/retired-key-a/delete",
				strings.NewReader(test.body),
			)
			request.AddCookie(cookie)
			request.Header.Set("Content-Type", test.contentType)
			request.Header.Set("X-SuperWisdom-CSRF", "1")
			recorder := perform(app.server, request)
			if recorder.Code != test.status {
				t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
			}
		})
	}
	if managementService.deleteCalls != 0 {
		t.Fatalf("delete calls = %d", managementService.deleteCalls)
	}
}

func TestRetiredDeleteErrorKeepsJob(t *testing.T) {
	app := newTestApp(t, true)
	job := &management.RetiredDeletionJob{
		ID:        "retired-delete-20261120T151100-test",
		Key:       "retired-key-a",
		ServiceID: "sample-app",
		State:     management.RetiredDeleteNeedsAttention,
		Error:     "归档清单不存在",
		CanRetry:  true,
	}
	managementService := &fakeManagement{
		deletionErr: &management.Error{
			Code:     "needs_attention",
			Message:  job.Error,
			Deletion: job,
		},
	}
	app.server.management = managementService
	cookie := login(t, app)

	request := retiredDeleteRequestFor(
		job.Key,
		management.RetiredDeleteRequest{ConfirmID: "sample-app"},
	)
	request.AddCookie(cookie)
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response errorResponse
	decodeResponse(t, recorder, &response)
	if response.Code != "needs_attention" || response.Deletion == nil ||
		response.Deletion.ID != job.ID || !response.Deletion.CanRetry {
		t.Fatalf("error response = %#v", response)
	}
}

func TestRetiredDeletionStatus(t *testing.T) {
	app := newTestApp(t, true)
	job := management.RetiredDeletionJob{
		ID:        "retired-delete-20261120T151100-test",
		Key:       "retired-key-a",
		ServiceID: "sample-app",
		State:     management.RetiredDeleteRunning,
	}
	managementService := &fakeManagement{deletionJob: job}
	app.server.management = managementService
	cookie := login(t, app)

	request := httptest.NewRequest(
		http.MethodGet,
		"/api/retired-deletions/"+job.ID,
		nil,
	)
	request.AddCookie(cookie)
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if managementService.deletionID != job.ID {
		t.Fatalf("deletion id = %q", managementService.deletionID)
	}
}

func TestProxyClientIdentityAndSecureCookie(t *testing.T) {
	app := newTestApp(t, true)
	request := loginRequestFor("/api/login", "admin", "secret")
	request.RemoteAddr = "127.0.0.1:45678"
	request.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.20")
	request.Header.Set("X-Forwarded-Proto", "https")
	recorder := perform(app.server, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Strict-Transport-Security"); got == "" {
		t.Fatal("Strict-Transport-Security missing for proxied HTTPS")
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatalf("cookies = %#v", cookies)
	}

	action := httptest.NewRequest(http.MethodPost, "/api/services/sample-app/actions/start", nil)
	action.AddCookie(cookies[0])
	action.Header.Set("X-SuperWisdom-CSRF", "1")
	action.RemoteAddr = "127.0.0.1:45678"
	action.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.20")
	if result := perform(app.server, action); result.Code != http.StatusOK {
		t.Fatalf("action status = %d, body = %s", result.Code, result.Body.String())
	}

	events := readAuditEvents(t, app.auditPath)
	if len(events) != 2 || events[0].RemoteIP != "198.51.100.20" {
		t.Fatalf("audit events = %#v", events)
	}
}

func TestRemoteIPOnlyTrustsForwardedHeaderFromLoopback(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.20")
	if got := remoteIP(request); got != "198.51.100.20" {
		t.Fatalf("remoteIP(loopback) = %q", got)
	}

	request = httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "192.0.2.50:1234"
	request.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := remoteIP(request); got != "192.0.2.50" {
		t.Fatalf("remoteIP(non-loopback) = %q", got)
	}
}

func TestContractZip(t *testing.T) {
	app := newTestApp(t, true)
	recorder := perform(app.server, httptest.NewRequest(http.MethodGet, "/contract/v1/template.zip", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("Content-Type = %q", got)
	}
	if recorder.Body.Len() < 1000 {
		t.Fatalf("zip is unexpectedly small: %d bytes", recorder.Body.Len())
	}
}

func TestContractV2Routes(t *testing.T) {
	app := newTestApp(t, true)

	zipRecorder := perform(app.server, httptest.NewRequest(http.MethodGet, "/contract/v2/template.zip", nil))
	if zipRecorder.Code != http.StatusOK {
		t.Fatalf("zip status = %d, body = %s", zipRecorder.Code, zipRecorder.Body.String())
	}
	if got := zipRecorder.Header().Get("Content-Disposition"); !strings.Contains(got, "superwisdom-contract-v2.zip") {
		t.Fatalf("Content-Disposition = %q", got)
	}

	schemaRecorder := perform(app.server, httptest.NewRequest(http.MethodGet, "/contract/v2/schema.json", nil))
	if schemaRecorder.Code != http.StatusOK {
		t.Fatalf("schema status = %d", schemaRecorder.Code)
	}
	if !strings.Contains(schemaRecorder.Body.String(), `"const": 2`) {
		t.Fatalf("v2 schema body = %s", schemaRecorder.Body.String())
	}

	versionRecorder := perform(app.server, httptest.NewRequest(http.MethodGet, "/contract/v2/version", nil))
	if versionRecorder.Code != http.StatusOK || strings.TrimSpace(versionRecorder.Body.String()) != "2.0.0" {
		t.Fatalf("version status = %d, body = %q", versionRecorder.Code, versionRecorder.Body.String())
	}

	missing := perform(app.server, httptest.NewRequest(http.MethodGet, "/contract/v2/winsw-template.xml", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("winsw v2 status = %d", missing.Code)
	}

	page := perform(app.server, httptest.NewRequest(http.MethodGet, "/contract/v2", nil))
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "/contract/v2/template.zip") {
		t.Fatalf("contract page status = %d", page.Code)
	}
}

func login(t *testing.T, app *testApp) *http.Cookie {
	t.Helper()
	recorder := perform(app.server, loginRequestFor("/api/login", "admin", "secret"))
	if recorder.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login cookies = %#v", cookies)
	}
	return cookies[0]
}

func loginRequestFor(target, username, rawPassword string) *http.Request {
	body, _ := json.Marshal(loginRequest{Username: username, Password: rawPassword})
	request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	return request
}

func uninstallRequestFor(payload management.UninstallRequest) *http.Request {
	body, _ := json.Marshal(payload)
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/services/sample-app/uninstall",
		strings.NewReader(string(body)),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	return request
}

func retiredDeleteRequestFor(key string, payload management.RetiredDeleteRequest) *http.Request {
	body, _ := json.Marshal(payload)
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/retired-services/"+key+"/delete",
		strings.NewReader(string(body)),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-SuperWisdom-CSRF", "1")
	return request
}

func perform(handler http.Handler, request *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func decodeResponse(t *testing.T, recorder *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.Unmarshal(recorder.Body.Bytes(), target); err != nil {
		t.Fatalf("decode response: %v (body: %s)", err, recorder.Body.String())
	}
}

func readAuditEvents(t *testing.T, path string) []audit.Event {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var events []audit.Event
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var event audit.Event
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatalf("decode audit event: %v", err)
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return events
}
