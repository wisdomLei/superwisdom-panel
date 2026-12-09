package management

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/control"
)

type fakeControl struct {
	status       control.Status
	executeErr   error
	deleteErr    error
	statusCalls  int
	executeCalls []control.Action
	deleteCalls  []string
}

func (f *fakeControl) Available() bool {
	return true
}

func (f *fakeControl) Status(_ context.Context, _ string) control.Status {
	f.statusCalls++
	return f.status
}

func (f *fakeControl) Execute(_ context.Context, _ string, action control.Action, _ time.Duration) (control.Status, error) {
	f.executeCalls = append(f.executeCalls, action)
	if f.executeErr != nil {
		return f.status, f.executeErr
	}
	switch action {
	case control.ActionStart:
		f.status = control.Status{State: "running", Available: true}
	case control.ActionStop:
		f.status = control.Status{State: "stopped", Available: true}
	case control.ActionRestart:
		f.status = control.Status{State: "running", Available: true}
	}
	return f.status, nil
}

func (f *fakeControl) Delete(_ context.Context, serviceName string) error {
	f.deleteCalls = append(f.deleteCalls, serviceName)
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.status = control.Status{State: "unavailable", Available: false, Missing: true}
	return nil
}

type fixture struct {
	manager     *Manager
	control     *fakeControl
	ingress     *fakeIngress
	root        string
	servicesDir string
	stateDir    string
	retiredDir  string
	project     string
	auditPath   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	servicesDir := filepath.Join(root, "services.d")
	stateDir := filepath.Join(root, "state")
	retiredDir := filepath.Join(root, "retired.d")
	project := filepath.Join(root, "sample-app")
	auditPath := filepath.Join(root, "audit", "actions.jsonl")
	for _, dir := range []string{servicesDir, project} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(project, "photo.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	auditLogger, err := audit.Open(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = auditLogger.Close() })

	controlManager := &fakeControl{status: control.Status{State: "running", Available: true}}
	ingressService := &fakeIngress{}
	manager, err := New(Options{
		ServicesDir:             servicesDir,
		ManagedRoots:            []string{root},
		ProtectedServices:       []string{"SuperWisdom.Nginx", "superwisdom-nginx.service", "SuperWisdom.Panel", "superwisdom-panel.service"},
		StateDir:                stateDir,
		RetiredDir:              retiredDir,
		Control:                 controlManager,
		Audit:                   auditLogger,
		Ingress:                 ingressService,
		ActionTimeout:           2 * time.Second,
		SizeTimeout:             time.Second,
		SizeCacheTTL:            time.Minute,
		Now:                     func() time.Time { return time.Unix(1700000000, 0).UTC() },
		SkipPermissionHardening: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager.quarantineRootFor = func(string) string {
		return filepath.Join(root, "_superwisdom-retired")
	}
	// Linux has no drive-letter volumes; the fixture uses a test directory as
	// the quarantine volume so the shared uninstall pipeline remains testable.
	if runtime.GOOS != "windows" {
		manager.sameVolumeFor = func(string, string) bool { return true }
	}
	writeManifest(t, servicesDir, "sample-app", project, true, "SuperWisdom.SampleApp")
	return &fixture{
		manager:     manager,
		control:     controlManager,
		ingress:     ingressService,
		root:        root,
		servicesDir: servicesDir,
		stateDir:    stateDir,
		retiredDir:  retiredDir,
		project:     project,
		auditPath:   auditPath,
	}
}

func writeManifest(t *testing.T, servicesDir, id, directory string, uninstall bool, target string) {
	t.Helper()
	payload := map[string]any{
		"schemaVersion": 2,
		"id":            id,
		"name":          strings.ToUpper(id),
		"homepage":      "https://" + id + ".panel.example.com",
		"control": map[string]any{
			"type":    "service",
			"actions": []string{"start", "stop", "restart"},
			"windows": map[string]any{"service": target},
			"linux":   map[string]any{"unit": linuxUnitFor(target)},
		},
		"management": map[string]any{
			"directory": directory,
		},
	}
	if uninstall {
		payload["management"].(map[string]any)["uninstall"] = map[string]any{"mode": "quarantine"}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(servicesDir, id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// linuxUnitFor derives the contract-v2 unit name used by the test fixtures.
func linuxUnitFor(service string) string {
	switch service {
	case "SuperWisdom.SampleApp":
		return "superwisdom-sample-app.service"
	case "SuperWisdom.Panel":
		return "superwisdom-panel.service"
	case "SuperWisdom.Nginx":
		return "superwisdom-nginx.service"
	default:
		return "superwisdom-" + strings.ToLower(strings.TrimPrefix(service, "SuperWisdom.")) + ".service"
	}
}

// currentServiceTarget resolves the control target the way the registry does
// for the platform running the tests.
func currentServiceTarget(service string) string {
	if runtime.GOOS == "windows" {
		return service
	}
	return linuxUnitFor(service)
}

func operationError(t *testing.T, err error) *Error {
	t.Helper()
	var result *Error
	if !errors.As(err, &result) {
		t.Fatalf("error type = %T, want *Error: %v", err, err)
	}
	return result
}

func findStep(operation *OperationInfo, name string) StepResult {
	if operation == nil {
		return StepResult{}
	}
	for _, step := range operation.Steps {
		if step.Name == name {
			return step
		}
	}
	return StepResult{}
}

func waitForSize(t *testing.T, manager *Manager, id, want string) Info {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		info, err := manager.Info(context.Background(), id, false)
		if err != nil {
			t.Fatalf("Info() error = %v", err)
		}
		if info.Size.Status == want {
			return info
		}
		if time.Now().After(deadline) {
			t.Fatalf("size status = %q, want %q", info.Size.Status, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestInfoReturnsManagementAndSize(t *testing.T) {
	f := newFixture(t)
	info, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.ID != "sample-app" || info.Directory != f.project {
		t.Fatalf("Info = %#v", info)
	}
	if !info.DirectoryExists || !info.DirectoryIsDirectory {
		t.Fatalf("directory flags = %#v", info)
	}
	info = waitForSize(t, f.manager, "sample-app", "available")
	if info.Size.Status != "available" || info.Size.Bytes == nil || *info.Size.Bytes != int64(len("keep me")) {
		t.Fatalf("Size = %#v", info.Size)
	}
	if info.QuarantineRoot != filepath.Join(f.root, "_superwisdom-retired") {
		t.Fatalf("QuarantineRoot = %q", info.QuarantineRoot)
	}
	if !info.Uninstall.Declared || !info.Uninstall.Available {
		t.Fatalf("Uninstall = %#v", info.Uninstall)
	}
	if info.Target != currentServiceTarget("SuperWisdom.SampleApp") || info.Protected {
		t.Fatalf("target/protected = %q/%v", info.Target, info.Protected)
	}
}

func TestInfoMissingDirectoryIsViewOnly(t *testing.T) {
	f := newFixture(t)
	if err := os.RemoveAll(f.project); err != nil {
		t.Fatal(err)
	}
	info, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.DirectoryExists || info.DirectoryIsDirectory {
		t.Fatalf("directory flags = %#v", info)
	}
	if info.Uninstall.Available || !info.Uninstall.Declared {
		t.Fatalf("Uninstall = %#v", info.Uninstall)
	}
	if !strings.Contains(info.Uninstall.Reason, "不存在") {
		t.Fatalf("reason = %q", info.Uninstall.Reason)
	}
}

func TestInfoWithoutUninstallPolicyIsViewOnly(t *testing.T) {
	f := newFixture(t)
	writeManifest(t, f.servicesDir, "sample-app", f.project, false, "SuperWisdom.SampleApp")
	info, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.Uninstall.Declared || info.Uninstall.Available {
		t.Fatalf("Uninstall = %#v", info.Uninstall)
	}
	if info.Uninstall.Reason == "" {
		t.Fatal("missing view-only reason")
	}
}

func TestInfoRoutesAndProtectedService(t *testing.T) {
	f := newFixture(t)
	originalRoots := f.manager.managedRoots
	t.Cleanup(func() {
		f.manager.managedRoots = originalRoots
	})
	f.manager.managedRoots = []string{filepath.Join(f.root, "allowed")}
	if err := os.MkdirAll(f.manager.managedRoots[0], 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.Uninstall.Available || !strings.Contains(info.Uninstall.Reason, "managed-roots") {
		t.Fatalf("outside-root availability = %#v", info.Uninstall)
	}

	f.manager.managedRoots = originalRoots
	writeManifest(t, f.servicesDir, "sample-app", f.project, true, "SuperWisdom.Panel")
	info, err = f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info(protected) error = %v", err)
	}
	if !info.Protected || info.Uninstall.Available || !strings.Contains(info.Uninstall.Reason, "受保护") {
		t.Fatalf("protected availability = %#v, protected=%v", info.Uninstall, info.Protected)
	}
}

func TestInfoRejectsCrossVolumeQuarantine(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("volume comparison is Windows-specific")
	}
	f := newFixture(t)
	f.manager.quarantineRootFor = func(string) string { return `Z:\_superwisdom-retired` }
	info, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.Uninstall.Available || !strings.Contains(info.Uninstall.Reason, "同一磁盘卷") {
		t.Fatalf("cross-volume availability = %#v", info.Uninstall)
	}
}

func TestInfoRejectsReparsePoint(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(f.root, "linked-project")
	if err := os.Symlink(f.project, link); err != nil {
		t.Skipf("cannot create directory symlink: %v", err)
	}
	writeManifest(t, f.servicesDir, "sample-app", link, true, "SuperWisdom.SampleApp")
	info, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.Uninstall.Available || !strings.Contains(info.Uninstall.Reason, "重解析点") {
		t.Fatalf("reparse availability = %#v", info.Uninstall)
	}
}

func TestCleanLocalPathRejectsUnsafePaths(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		valid bool
	}{
		{name: "absolute", path: `C:\projects\album`, valid: true},
		{name: "relative", path: `projects\album`},
		{name: "unc", path: `\\server\share\album`},
		{name: "device", path: `\\?\C:\projects\album`},
		{name: "volume root", path: `C:\`},
	}
	if runtime.GOOS != "windows" {
		t.Skip("Windows path validation")
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, problem := cleanLocalPath(test.path, false)
			if (problem == "") != test.valid {
				t.Fatalf("cleanLocalPath(%q) problem = %q, valid=%v", test.path, problem, test.valid)
			}
		})
	}
}

func TestSizeTimeoutIsCached(t *testing.T) {
	f := newFixture(t)
	var calls atomic.Int32
	f.manager.activeSizeTimeout = 5 * time.Millisecond
	f.manager.scanSize = func(ctx context.Context, _ string) (int64, error) {
		calls.Add(1)
		<-ctx.Done()
		return 0, ctx.Err()
	}
	first, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("first Info() error = %v", err)
	}
	if first.Size.Status != "scanning" {
		t.Fatalf("first size = %#v, want scanning", first.Size)
	}
	timedOut := waitForSize(t, f.manager, "sample-app", "timeout")
	if timedOut.Size.Error == "" {
		t.Fatalf("timeout size = %#v", timedOut.Size)
	}
	second, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("second Info() error = %v", err)
	}
	if second.Size.Status != "timeout" {
		t.Fatalf("cached size = %#v", second.Size)
	}
	if calls.Load() != 1 {
		t.Fatalf("scan calls = %d, want one cached scan", calls.Load())
	}
}

func TestConcurrentSizeRequestsStartOneScan(t *testing.T) {
	f := newFixture(t)
	var calls atomic.Int32
	release := make(chan struct{})
	f.manager.scanSize = func(ctx context.Context, _ string) (int64, error) {
		calls.Add(1)
		select {
		case <-release:
			return 4096, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}

	const requests = 8
	var wg sync.WaitGroup
	errs := make(chan error, requests)
	for range requests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.manager.Info(context.Background(), "sample-app", false)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Info() error = %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("scan calls = %d, want one", calls.Load())
	}

	close(release)
	info := waitForSize(t, f.manager, "sample-app", "available")
	if info.Size.Bytes == nil || *info.Size.Bytes != 4096 {
		t.Fatalf("size = %#v", info.Size)
	}
	if calls.Load() != 1 {
		t.Fatalf("scan calls after completion = %d, want one", calls.Load())
	}
}

func TestRefreshSizeKeepsOldValueWhileRescanning(t *testing.T) {
	f := newFixture(t)
	var calls atomic.Int32
	var size atomic.Int64
	size.Store(100)
	f.manager.scanSize = func(context.Context, string) (int64, error) {
		calls.Add(1)
		return size.Load(), nil
	}

	first, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("first Info() error = %v", err)
	}
	if first.Size.Status != "scanning" {
		t.Fatalf("first size = %#v, want scanning", first.Size)
	}
	first = waitForSize(t, f.manager, "sample-app", "available")
	if first.Size.Bytes == nil || *first.Size.Bytes != 100 {
		t.Fatalf("first size = %#v", first.Size)
	}

	size.Store(200)
	refreshed, err := f.manager.Info(context.Background(), "sample-app", true)
	if err != nil {
		t.Fatalf("refresh Info() error = %v", err)
	}
	if refreshed.Size.Status != "scanning" || refreshed.Size.Bytes == nil || *refreshed.Size.Bytes != 100 {
		t.Fatalf("refresh size = %#v, want old value while scanning", refreshed.Size)
	}

	deadline := time.Now().Add(3 * time.Second)
	var updated Info
	for {
		updated, err = f.manager.Info(context.Background(), "sample-app", false)
		if err != nil {
			t.Fatalf("Info() error = %v", err)
		}
		if updated.Size.Status == "available" && updated.Size.Bytes != nil && *updated.Size.Bytes == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("updated size = %#v", updated.Size)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if calls.Load() != 2 {
		t.Fatalf("scan calls = %d, want two", calls.Load())
	}

	cached, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("cached Info() error = %v", err)
	}
	if cached.Size.Status != "available" || cached.Size.Bytes == nil || *cached.Size.Bytes != 200 {
		t.Fatalf("cached size = %#v", cached.Size)
	}
	if calls.Load() != 2 {
		t.Fatalf("cache miss: scan calls = %d", calls.Load())
	}
}

func TestUninstallSuccessQuarantinesAndArchives(t *testing.T) {
	f := newFixture(t)
	result, err := f.manager.Uninstall(context.Background(), "sample-app", UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}, "admin", "192.0.2.50")
	if err != nil {
		t.Fatalf("Uninstall() error = %v", err)
	}
	if result.State != OperationCompleted || result.QuarantinePath == "" {
		t.Fatalf("result = %#v", result)
	}
	if !strings.HasPrefix(result.QuarantinePath, filepath.Join(f.root, "_superwisdom-retired")+string(filepath.Separator)) {
		t.Fatalf("QuarantinePath = %q", result.QuarantinePath)
	}
	if _, statErr := os.Stat(filepath.Join(result.QuarantinePath, "photo.txt")); statErr != nil {
		t.Fatalf("quarantined file: %v", statErr)
	}
	if _, statErr := os.Stat(f.project); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("original project still exists: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(f.servicesDir, "sample-app.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("manifest still exists: %v", statErr)
	}
	archives, globErr := filepath.Glob(filepath.Join(f.retiredDir, "sample-app-*.json"))
	if globErr != nil || len(archives) != 1 {
		t.Fatalf("archived manifests = %#v, err=%v", archives, globErr)
	}
	record, err := f.manager.loadOperation("sample-app")
	if err != nil {
		t.Fatalf("loadOperation() error = %v", err)
	}
	if record == nil || record.State != OperationCompleted {
		t.Fatalf("operation record = %#v", record)
	}
	if len(f.control.deleteCalls) != 1 || len(f.control.executeCalls) != 1 {
		t.Fatalf("control calls = delete:%#v execute:%#v", f.control.deleteCalls, f.control.executeCalls)
	}
	auditData, err := os.ReadFile(f.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(auditData), `"action":"uninstall"`) ||
		!strings.Contains(string(auditData), `"result":"succeeded"`) {
		t.Fatalf("audit log = %s", auditData)
	}
}

func TestQuarantinePathProblemUsesProductionRootWithoutTestSeam(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("production quarantine root uses drive-letter volumes")
	}
	f := newFixture(t)
	f.manager.quarantineRootFor = nil
	root := quarantineRoot(f.project)
	record := &operationRecord{
		ID:             "sample-app",
		Directory:      f.project,
		QuarantinePath: filepath.Join(root, "sample-app-20261120T000000.000000000Z"),
	}
	if problem := f.manager.quarantinePathProblem(record); problem != "" {
		t.Fatalf("quarantinePathProblem() = %q", problem)
	}
}

func TestUninstallStopFailureKeepsDirectory(t *testing.T) {
	f := newFixture(t)
	f.control.executeErr = errors.New("SCM refused stop")
	_, err := f.manager.Uninstall(context.Background(), "sample-app", UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}, "admin", "192.0.2.50")
	if err == nil {
		t.Fatal("Uninstall() error = nil")
	}
	operation := operationError(t, err)
	if operation.Code != "uninstall_failed" || operation.Operation == nil {
		t.Fatalf("operation error = %#v", operation)
	}
	if step := findStep(operation.Operation, StepStop); step.Status != StepFailed {
		t.Fatalf("stop step = %#v", step)
	}
	if _, statErr := os.Stat(filepath.Join(f.project, "photo.txt")); statErr != nil {
		t.Fatalf("original project missing: %v", statErr)
	}
	if operation.Operation.QuarantinePath == "" {
		t.Fatal("operation did not record a quarantine path")
	}
	if _, statErr := os.Stat(operation.Operation.QuarantinePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("project was moved into quarantine: %v", statErr)
	}
}

func TestUninstallMoveFailureKeepsDirectory(t *testing.T) {
	f := newFixture(t)
	f.manager.moveDirectory = func(string, string) error { return errors.New("volume busy") }
	_, err := f.manager.Uninstall(context.Background(), "sample-app", UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}, "admin", "192.0.2.50")
	if err == nil {
		t.Fatal("Uninstall() error = nil")
	}
	operation := operationError(t, err)
	if step := findStep(operation.Operation, StepMove); step.Status != StepFailed {
		t.Fatalf("move step = %#v", step)
	}
	if _, statErr := os.Stat(filepath.Join(f.project, "photo.txt")); statErr != nil {
		t.Fatalf("original project missing: %v", statErr)
	}
	if operation.Operation.QuarantinePath == "" {
		t.Fatal("operation did not record a quarantine path")
	}
	if _, statErr := os.Stat(operation.Operation.QuarantinePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("project was moved into quarantine: %v", statErr)
	}
}

func TestUninstallDeleteFailureRollsBackDirectory(t *testing.T) {
	f := newFixture(t)
	f.control.deleteErr = errors.New("SCM delete failed")
	_, err := f.manager.Uninstall(context.Background(), "sample-app", UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}, "admin", "192.0.2.50")
	if err == nil {
		t.Fatal("Uninstall() error = nil")
	}
	operation := operationError(t, err)
	if operation.Code != "uninstall_rolled_back" || operation.Operation == nil {
		t.Fatalf("operation error = %#v", operation)
	}
	if step := findStep(operation.Operation, StepMove); step.Status != StepRolledBack {
		t.Fatalf("move step = %#v", step)
	}
	if _, statErr := os.Stat(filepath.Join(f.project, "photo.txt")); statErr != nil {
		t.Fatalf("original project missing: %v", statErr)
	}
	if operation.Operation.QuarantinePath == "" {
		t.Fatal("operation did not record a quarantine path")
	}
	if _, statErr := os.Stat(operation.Operation.QuarantinePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("quarantine remains: %v", statErr)
	}
	if len(f.control.executeCalls) != 2 {
		t.Fatalf("execute calls = %#v, want stop and restore start", f.control.executeCalls)
	}
}

func TestUninstallArchiveFailureCanResume(t *testing.T) {
	f := newFixture(t)
	var attempts atomic.Int32
	f.manager.archiveFile = func(source, destination string) error {
		if attempts.Add(1) == 1 {
			return errors.New("archive target busy")
		}
		return os.Rename(source, destination)
	}
	request := UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}
	_, err := f.manager.Uninstall(context.Background(), "sample-app", request, "admin", "192.0.2.50")
	if err == nil {
		t.Fatal("first Uninstall() error = nil")
	}
	first := operationError(t, err)
	if step := findStep(first.Operation, StepArchive); step.Status != StepFailed {
		t.Fatalf("archive step = %#v", step)
	}
	if _, statErr := os.Stat(filepath.Join(f.servicesDir, "sample-app.json")); statErr != nil {
		t.Fatalf("manifest should still exist: %v", statErr)
	}

	result, err := f.manager.Uninstall(context.Background(), "sample-app", request, "admin", "192.0.2.50")
	if err != nil {
		t.Fatalf("resume Uninstall() error = %v", err)
	}
	if result.State != OperationCompleted {
		t.Fatalf("resume result = %#v", result)
	}
	if attempts.Load() != 2 {
		t.Fatalf("archive attempts = %d", attempts.Load())
	}
	if _, statErr := os.Stat(filepath.Join(f.servicesDir, "sample-app.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("manifest still present after resume: %v", statErr)
	}
}

func TestCompletedOperationCannotStartAgainWhileManifestExists(t *testing.T) {
	f := newFixture(t)
	manifestPath := filepath.Join(f.servicesDir, "sample-app.json")
	record := newOperation(
		"sample-app",
		"FAMILY-ALBUM",
		currentServiceTarget("SuperWisdom.SampleApp"),
		f.project,
		manifestPath,
		filepath.Join(f.root, "_superwisdom-retired", "sample-app-old"),
		filepath.Join(f.retiredDir, "sample-app-old.json"),
		true,
		f.manager.now().UTC(),
	)
	record.State = OperationCompleted
	for index := range record.Steps {
		record.Steps[index].Status = StepSucceeded
	}
	if err := f.manager.saveOperation(record); err != nil {
		t.Fatal(err)
	}
	_, err := f.manager.Uninstall(context.Background(), "sample-app", UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}, "admin", "192.0.2.50")
	if err == nil {
		t.Fatal("Uninstall() error = nil")
	}
	operation := operationError(t, err)
	if operation.Code != "operation_conflict" {
		t.Fatalf("operation code = %q", operation.Code)
	}
}
