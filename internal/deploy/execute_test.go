package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/control"
)

type scriptedControl struct {
	mu       sync.Mutex
	status   control.Status
	failStop bool
}

func (c *scriptedControl) Available() bool {
	return true
}

func (c *scriptedControl) Status(_ context.Context, _ string) control.Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *scriptedControl) Execute(
	_ context.Context,
	_ string,
	action control.Action,
	_ time.Duration,
) (control.Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch action {
	case control.ActionStop:
		if c.failStop {
			c.failStop = false
			return c.status, errors.New("stop failed")
		}
		c.status.State = "stopped"
	case control.ActionStart:
		c.status.Missing = false
		c.status.Available = true
		c.status.State = "running"
	}
	return c.status, nil
}

func (c *scriptedControl) Delete(_ context.Context, _ string) error {
	return nil
}

func (c *scriptedControl) markInstalled() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status.Missing = false
	c.status.State = "stopped"
}

func (c *scriptedControl) markMissing() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status.Missing = true
	c.status.State = "stopped"
}

func TestQuarantineFirstInstallLayoutAllowsMissingService(t *testing.T) {
	fixture := newExecFixture(t)
	fixture.control.mu.Lock()
	fixture.control.status = control.Status{
		State:     "unavailable",
		Available: false,
		Missing:   true,
	}
	fixture.control.mu.Unlock()

	installRoot := filepath.Join(fixture.deployRoot, "sample-app")
	if err := os.MkdirAll(filepath.Join(installRoot, "app"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installRoot, "app", "marker.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination, err := fixture.manager.quarantineFirstInstallLayout("job-1", jobRecord{
		Job: Job{
			InstallRoot:   installRoot,
			TargetService: "SuperWisdom.Sample",
		},
	})
	if err != nil {
		t.Fatalf("quarantineFirstInstallLayout() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "app", "marker.txt")); err != nil {
		t.Fatalf("quarantined marker: %v", err)
	}
	if _, err := os.Stat(installRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("install root still exists: %v", err)
	}
}

type execFixture struct {
	manager     *Manager
	control     *scriptedControl
	ingress     *fakeIngress
	root        string
	servicesDir string
	deployRoot  string
}

func newExecFixture(t *testing.T) *execFixture {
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
	controlManager := &scriptedControl{status: control.Status{
		State:     "stopped",
		Available: true,
		Missing:   true,
	}}
	ingressService := &fakeIngress{}
	manager, err := New(Options{
		ServicesDir:       servicesDir,
		DeployRoot:        deployRoot,
		ManagedRoots:      []string{root},
		ProtectedServices: []string{"SuperWisdom.Nginx", "superwisdom-nginx.service", "SuperWisdom.Panel", "superwisdom-panel.service"},
		WinSWExe:          winsw,
		StateDir:          filepath.Join(root, "state"),
		Control:           controlManager,
		Ingress:           ingressService,
		IngressDomain:     "panel.example.com",
		AvailableDisk: func(string) (uint64, error) {
			return 1 << 40, nil
		},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	manager.runCommand = func(_ context.Context, _ string, _ string, args ...string) ([]byte, error) {
		for _, argument := range args {
			switch strings.ToLower(argument) {
			case "install", "enable":
				controlManager.markInstalled()
			case "uninstall", "--now":
				controlManager.markMissing()
			}
		}
		return nil, nil
	}
	manager.systemdUnitDir = filepath.Join(root, "systemd")
	manager.healthDelay = 0
	manager.healthTimeout = 200 * time.Millisecond
	return &execFixture{
		manager:     manager,
		control:     controlManager,
		ingress:     ingressService,
		root:        root,
		servicesDir: servicesDir,
		deployRoot:  deployRoot,
	}
}

func (f *execFixture) upload(t *testing.T, release Release, payload string) Job {
	t.Helper()
	projectRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectRoot, "dist"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(projectRoot, "dist", "sample.exe"),
		[]byte(payload),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	packagePath := filepath.Join(t.TempDir(), release.ID+".zip")
	info, err := CreatePackage(release, projectRoot, packagePath)
	if err != nil {
		t.Fatalf("CreatePackage() error = %v", err)
	}
	data, err := os.ReadFile(packagePath)
	if err != nil {
		t.Fatal(err)
	}
	job, err := f.manager.Upload(
		context.Background(),
		release.ID,
		info.Hash,
		"test",
		bytes.NewReader(data),
	)
	if err != nil {
		t.Fatalf("Upload() error = %v", err)
	}
	return job
}

func (f *execFixture) approve(t *testing.T, job Job) Job {
	t.Helper()
	if _, err := f.manager.Approve(
		context.Background(),
		job.ID,
		job.ServiceID,
		job.PackageSHA256,
		"admin",
		"127.0.0.1",
	); err != nil {
		t.Fatalf("Approve() error = %v", err)
	}
	return waitForJob(t, f.manager, job.ID)
}

func waitForJob(t *testing.T, manager *Manager, id string) Job {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		job, err := manager.GetJob(id)
		if err != nil {
			t.Fatalf("GetJob() error = %v", err)
		}
		switch job.Status {
		case StatusSucceeded, StatusFailed, StatusNeedsAttention, StatusRejected:
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("deployment %s did not reach a terminal state", id)
	return Job{}
}

func newHealthServer(t *testing.T, status int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestExecuteFirstInstallPublishesManifest(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusOK)
	release := platformRelease()
	release.Health = health.URL + "/healthz"

	job := fixture.upload(t, release, "first-version")
	if !job.FirstInstall {
		t.Fatal("first upload was not marked as a first install")
	}
	job = fixture.approve(t, job)
	if job.Status != StatusSucceeded {
		t.Fatalf("status = %s, error = %s", job.Status, job.Error)
	}

	installRoot := filepath.Join(fixture.deployRoot, release.ID)
	appPath := filepath.Join(installRoot, "app", "dist", "sample.exe")
	data, err := os.ReadFile(appPath)
	if err != nil {
		t.Fatalf("read installed app: %v", err)
	}
	if string(data) != "first-version" {
		t.Fatalf("installed payload = %q", data)
	}
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(filepath.Join(installRoot, "service", "SuperWisdom.Sample.xml")); err != nil {
			t.Fatalf("WinSW config missing: %v", err)
		}
	} else {
		if _, err := os.Stat(filepath.Join(fixture.manager.systemdUnitDir, "superwisdom-sample.service")); err != nil {
			t.Fatalf("systemd unit missing: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(installRoot, "config", "ingress.nginx.conf")); err != nil {
		t.Fatalf("ingress config copy missing: %v", err)
	}
	applied := fixture.ingress.appliedSites()
	if len(applied) != 1 || applied[0].Host != release.Ingress.Host {
		t.Fatalf("applied ingress sites = %#v", applied)
	}

	manifestData, err := os.ReadFile(filepath.Join(fixture.servicesDir, release.ID+".json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var published map[string]any
	if err := json.Unmarshal(manifestData, &published); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if published["version"] != release.Version {
		t.Fatalf("manifest version = %v", published["version"])
	}
	management, ok := published["management"].(map[string]any)
	if !ok || management["directory"] != installRoot {
		t.Fatalf("manifest management = %#v", published["management"])
	}
	logs, ok := management["logs"].(map[string]any)
	if !ok || logs["directory"] != "logs" {
		t.Fatalf("manifest logs = %#v", management["logs"])
	}
	for _, step := range job.Steps {
		if step.Status == StepFailed {
			t.Fatalf("step %s failed: %s", step.Name, step.Message)
		}
	}
}

func TestBuildWinSWConfigUsesBaseRelativePaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WinSW configuration is Windows-specific")
	}
	record := jobRecord{Job: Job{InstallRoot: `D:\SuperWisdomApps\sample`}}
	release := Release{
		ID:     "sample",
		Name:   "Sample",
		Health: "http://127.0.0.1:12345/healthz",
	}
	release.Service.Name = "SuperWisdom.Sample"
	release.Service.Entrypoint = "dist/sample.exe"
	release.Service.WorkingDirectory = "dist"
	release.Service.Environment = map[string]string{
		"ZETA":        "last",
		"ALPHA":       "one&two",
		"swp_log_dir": `D:\untrusted`,
	}
	release.Service.Arguments = []string{"-version", "1.0.0"}

	data, err := buildWinSWConfig(record, release)
	if err != nil {
		t.Fatalf("buildWinSWConfig() error = %v", err)
	}
	config := string(data)
	for _, want := range []string{
		`<executable>%BASE%\..\app\dist\sample.exe</executable>`,
		`<workingdirectory>%BASE%\..\app\dist</workingdirectory>`,
		`<env name="ALPHA" value="one&amp;two"></env>`,
		`<env name="ZETA" value="last"></env>`,
		`<env name="SWP_LOG_DIR" value="%BASE%\..\logs"></env>`,
		`<logpath>%BASE%\..\logs</logpath>`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
	if strings.Index(config, `name="ALPHA"`) > strings.Index(config, `name="ZETA"`) {
		t.Fatalf("environment variables are not sorted:\n%s", config)
	}
	if strings.Count(strings.ToLower(config), `name="swp_log_dir"`) != 1 ||
		strings.Contains(config, `D:\untrusted`) {
		t.Fatalf("reserved log environment was not safely overwritten:\n%s", config)
	}
	if strings.Index(config, `<env`) < strings.Index(config, `<workingdirectory>`) ||
		strings.Index(config, `<env`) > strings.Index(config, `<argument>`) {
		t.Fatalf("environment variables are not between workingdirectory and argument:\n%s", config)
	}
}

func TestDirectorySizeSmallDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "marker.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	size, err := directorySize(root)
	if err != nil {
		t.Fatalf("directorySize() error = %v", err)
	}
	if size != 4 {
		t.Fatalf("directorySize() = %d, want 4", size)
	}
}

func TestExecuteHealthFailureRollsBackFirstInstall(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusServiceUnavailable)
	release := platformRelease()
	release.Health = health.URL + "/healthz"

	job := fixture.approve(t, fixture.upload(t, release, "broken-version"))
	if job.Status != StatusFailed {
		t.Fatalf("status = %s, error = %s", job.Status, job.Error)
	}
	if !strings.Contains(job.Warning, "已回滚") {
		t.Fatalf("warning = %q", job.Warning)
	}
	if _, err := os.Stat(filepath.Join(fixture.servicesDir, release.ID+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed first install published a manifest: %v", err)
	}
	installRoot := filepath.Join(fixture.deployRoot, release.ID)
	if _, err := os.Stat(installRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed first install left its layout in place: %v", err)
	}
	retired, err := os.ReadDir(filepath.Join(fixture.deployRoot, retiredRootDirectory))
	if err != nil || len(retired) == 0 {
		t.Fatalf("retired layout missing: entries=%d error=%v", len(retired), err)
	}
}

func TestExecuteUpdateStopFailureLeavesPreviousVersion(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusOK)
	first := platformRelease()
	first.Health = health.URL + "/healthz"
	job := fixture.approve(t, fixture.upload(t, first, "version-one"))
	if job.Status != StatusSucceeded {
		t.Fatalf("first install status = %s, error = %s", job.Status, job.Error)
	}

	fixture.control.mu.Lock()
	fixture.control.failStop = true
	fixture.control.mu.Unlock()
	second := first
	second.Version = "1.2.4"
	job = fixture.approve(t, fixture.upload(t, second, "version-two"))
	if job.Status != StatusFailed {
		t.Fatalf("update status = %s, error = %s", job.Status, job.Error)
	}
	if !strings.Contains(job.Error, "停止现有服务") {
		t.Fatalf("update error = %q", job.Error)
	}
	appPath := filepath.Join(fixture.deployRoot, first.ID, "app", "dist", "sample.exe")
	data, err := os.ReadFile(appPath)
	if err != nil {
		t.Fatalf("read app: %v", err)
	}
	if string(data) != "version-one" {
		t.Fatalf("app was changed after a stop failure: %q", data)
	}
	if version := manifestVersion(t, fixture.servicesDir, first.ID); version != "1.2.3" {
		t.Fatalf("manifest version = %q", version)
	}
}

func TestExecuteUpdateHealthFailureRestoresPreviousVersion(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusOK)
	first := platformRelease()
	first.Health = health.URL + "/healthz"
	first.Data.Directories = []string{"state"}
	job := fixture.approve(t, fixture.upload(t, first, "version-one"))
	if job.Status != StatusSucceeded {
		t.Fatalf("first install status = %s, error = %s", job.Status, job.Error)
	}
	stateFile := filepath.Join(fixture.deployRoot, first.ID, "data", "state", "marker.txt")
	if err := os.WriteFile(stateFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	second := first
	second.Version = "1.2.4"
	second.Health = "http://127.0.0.1:1/healthz"
	job = fixture.approve(t, fixture.upload(t, second, "version-two"))
	if job.Status != StatusFailed {
		t.Fatalf("update status = %s, error = %s", job.Status, job.Error)
	}
	if !strings.Contains(job.Warning, "已回滚") {
		t.Fatalf("warning = %q", job.Warning)
	}
	appPath := filepath.Join(fixture.deployRoot, first.ID, "app", "dist", "sample.exe")
	data, err := os.ReadFile(appPath)
	if err != nil {
		t.Fatalf("read app: %v", err)
	}
	if string(data) != "version-one" {
		t.Fatalf("rollback did not restore the previous app: %q", data)
	}
	if version := manifestVersion(t, fixture.servicesDir, first.ID); version != "1.2.3" {
		t.Fatalf("manifest version = %q", version)
	}
	data, err = os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("read state after rollback: %v", err)
	}
	if string(data) != "keep" {
		t.Fatalf("state after rollback = %q", data)
	}
}

func manifestVersion(t *testing.T, servicesDir, id string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(servicesDir, id+".json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var published struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &published); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	return published.Version
}

func TestExecuteIngressFailureRollsBackFirstInstall(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusOK)
	release := platformRelease()
	release.Health = health.URL + "/healthz"
	fixture.ingress.failApply = errors.New("nginx -t failed")

	job := fixture.approve(t, fixture.upload(t, release, "first-version"))
	if job.Status != StatusFailed {
		t.Fatalf("status = %s, error = %s", job.Status, job.Error)
	}
	if !strings.Contains(job.Error, "写入 nginx 入口") {
		t.Fatalf("error = %q", job.Error)
	}
	if len(fixture.ingress.restoredChanges()) != 0 {
		t.Fatal("rollback restored an ingress change that was never applied")
	}
	if _, err := os.Stat(filepath.Join(fixture.servicesDir, release.ID+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("manifest was published after an ingress failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fixture.deployRoot, release.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first install layout was left in place: %v", err)
	}
}

func TestExecuteManifestFailureRestoresIngress(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusOK)
	release := platformRelease()
	release.Health = health.URL + "/healthz"
	job := fixture.upload(t, release, "first-version")
	fixture.manager.writeManifest = func(string, []byte, bool) error {
		return errors.New("services directory is read-only")
	}

	job = fixture.approve(t, job)
	if job.Status != StatusFailed {
		t.Fatalf("status = %s, error = %s", job.Status, job.Error)
	}
	if !strings.Contains(job.Error, "发布服务清单") {
		t.Fatalf("error = %q", job.Error)
	}
	if len(fixture.ingress.appliedSites()) != 1 {
		t.Fatalf("applied ingress sites = %#v", fixture.ingress.appliedSites())
	}
	restored := fixture.ingress.restoredChanges()
	if len(restored) != 1 || restored[0].ServiceID != release.ID {
		t.Fatalf("restored ingress changes = %#v", restored)
	}
}

func TestExecuteWithoutIngressRemovesStaleSite(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusOK)
	release := platformRelease()
	release.Health = health.URL + "/healthz"
	release.Ingress = nil

	job := fixture.approve(t, fixture.upload(t, release, "first-version"))
	if job.Status != StatusSucceeded {
		t.Fatalf("status = %s, error = %s", job.Status, job.Error)
	}
	if len(fixture.ingress.appliedSites()) != 0 {
		t.Fatalf("applied ingress sites = %#v", fixture.ingress.appliedSites())
	}
	removed := fixture.ingress.removedServices()
	if len(removed) != 1 || removed[0] != release.ID {
		t.Fatalf("removed ingress sites = %#v", removed)
	}
	var ingressStep JobStep
	for _, step := range job.Steps {
		if step.Name == StepIngress {
			ingressStep = step
		}
	}
	if ingressStep.Status != StepSkipped {
		t.Fatalf("ingress step = %#v", ingressStep)
	}
}

func TestMoveDirectoryRetriesWhileLocked(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "app")
	if err := os.Mkdir(source, 0o750); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "releases", "old")
	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
		t.Fatal(err)
	}

	attempts := 0
	manager := &Manager{
		moveRetryDelay: time.Millisecond,
		movePath: func(from, to string) error {
			attempts++
			if attempts <= 3 {
				return &os.PathError{Op: "rename", Path: from, Err: fs.ErrPermission}
			}
			return os.Rename(from, to)
		},
	}
	if err := manager.moveDirectory(source, destination); err != nil {
		t.Fatalf("moveDirectory() error = %v", err)
	}
	if attempts != 4 {
		t.Fatalf("rename attempts = %d, want 4", attempts)
	}
	if _, err := os.Stat(destination); err != nil {
		t.Fatalf("destination missing after retry: %v", err)
	}
}

func TestMoveDirectoryStopsAfterRetryLimit(t *testing.T) {
	attempts := 0
	manager := &Manager{
		moveRetryDelay: time.Millisecond,
		movePath: func(string, string) error {
			attempts++
			return fs.ErrPermission
		},
	}
	err := manager.moveDirectory("source", "destination")
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("moveDirectory() error = %v, want permission error", err)
	}
	if attempts != moveRetryAttempts {
		t.Fatalf("rename attempts = %d, want %d", attempts, moveRetryAttempts)
	}
	if !strings.Contains(err.Error(), "仍被占用") {
		t.Fatalf("error = %v, want occupied-directory message", err)
	}
}

func TestMoveDirectoryDoesNotRetryMissingSource(t *testing.T) {
	attempts := 0
	manager := &Manager{
		moveRetryDelay: time.Millisecond,
		movePath: func(string, string) error {
			attempts++
			return fs.ErrNotExist
		},
	}
	if err := manager.moveDirectory("source", "destination"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("moveDirectory() error = %v, want not-exist", err)
	}
	if attempts != 1 {
		t.Fatalf("rename attempts = %d, want 1", attempts)
	}
}

func TestExecuteReconcilesLeftoverAppProcesses(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusOK)
	first := platformRelease()
	first.Health = health.URL + "/healthz"
	job := fixture.approve(t, fixture.upload(t, first, "version-one"))
	if job.Status != StatusSucceeded {
		t.Fatalf("first install status = %s, error = %s", job.Status, job.Error)
	}

	expectedRoot := filepath.Join(fixture.deployRoot, first.ID)
	var roots []string
	fixture.manager.stopAppProcesses = func(root string, _, _ time.Duration) (int, error) {
		roots = append(roots, root)
		return 2, nil
	}

	second := first
	second.Version = "1.2.4"
	job = fixture.approve(t, fixture.upload(t, second, "version-two"))
	if job.Status != StatusSucceeded {
		t.Fatalf("update status = %s, error = %s", job.Status, job.Error)
	}
	if len(roots) != 1 || !strings.EqualFold(roots[0], expectedRoot) {
		t.Fatalf("stopAppProcesses roots = %v, want [%s]", roots, expectedRoot)
	}
	stopMessage := ""
	for _, step := range job.Steps {
		if step.Name == StepStop {
			stopMessage = step.Message
		}
	}
	if !strings.Contains(stopMessage, "残留进程") {
		t.Fatalf("stop step message = %q, want leftover-process note", stopMessage)
	}
}

func TestExecuteLeftoverAppProcessFailureLeavesPreviousVersion(t *testing.T) {
	fixture := newExecFixture(t)
	health := newHealthServer(t, http.StatusOK)
	first := platformRelease()
	first.Health = health.URL + "/healthz"
	job := fixture.approve(t, fixture.upload(t, first, "version-one"))
	if job.Status != StatusSucceeded {
		t.Fatalf("first install status = %s, error = %s", job.Status, job.Error)
	}

	fixture.manager.stopAppProcesses = func(string, time.Duration, time.Duration) (int, error) {
		return 0, errors.New("core process still running")
	}
	second := first
	second.Version = "1.2.4"
	job = fixture.approve(t, fixture.upload(t, second, "version-two"))
	if job.Status != StatusFailed {
		t.Fatalf("update status = %s, error = %s", job.Status, job.Error)
	}
	if !strings.Contains(job.Error, "旧程序进程") || !strings.Contains(job.Error, "core process still running") {
		t.Fatalf("update error = %q", job.Error)
	}
	appPath := filepath.Join(fixture.deployRoot, first.ID, "app", "dist", "sample.exe")
	data, err := os.ReadFile(appPath)
	if err != nil {
		t.Fatalf("read app: %v", err)
	}
	if string(data) != "version-one" {
		t.Fatalf("app was changed after a leftover-process failure: %q", data)
	}
	if version := manifestVersion(t, fixture.servicesDir, first.ID); version != "1.2.3" {
		t.Fatalf("manifest version = %q", version)
	}
}
