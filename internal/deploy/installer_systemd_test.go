package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/control"
)

type installerFixture struct {
	manager   *Manager
	installer *systemdInstaller
	control   *scriptedControl
	unitDir   string
	record    jobRecord
	spec      installSpec
	commands  []string
}

func newInstallerFixture(t *testing.T, firstInstall bool) *installerFixture {
	t.Helper()
	root := t.TempDir()
	unitDir := filepath.Join(root, "units")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	installRoot := filepath.Join(root, "install")
	if err := os.MkdirAll(installRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	controlManager := &scriptedControl{status: control.Status{
		State:     "stopped",
		Available: true,
		Missing:   false,
	}}
	fixture := &installerFixture{
		control: controlManager,
		unitDir: unitDir,
		record: jobRecord{Job: Job{
			ID:           "job-1",
			InstallRoot:  installRoot,
			FirstInstall: firstInstall,
		}},
	}
	fixture.manager = &Manager{
		systemdUnitDir: unitDir,
		serviceTimeout: time.Second,
		serviceUser:    "svc-user",
		serviceGroup:   "svc-group",
		control:        controlManager,
		runCommand: func(_ context.Context, name, _ string, args ...string) ([]byte, error) {
			fixture.commands = append(fixture.commands, name+" "+strings.Join(args, " "))
			return nil, nil
		},
	}
	fixture.installer = &systemdInstaller{manager: fixture.manager}
	release := validV2Release()
	release.Service.Entrypoint = "bin/sample"
	release.Service.WorkingDirectory = "."
	release.Service.Environment = map[string]string{
		"ZETA":        "last",
		"ALPHA":       "one two",
		"swp_log_dir": "/tmp/untrusted",
	}
	release.Service.Arguments = []string{"--port", "1234", "--name", "hello world", "100%"}
	release.Service.StartTimeoutSeconds = 42
	fixture.spec = installSpec{
		InstallRoot:  installRoot,
		Release:      release,
		ServiceName:  "superwisdom-sample.service",
		FirstInstall: firstInstall,
	}
	return fixture
}

func TestBuildSystemdUnit(t *testing.T) {
	data, err := buildSystemdUnit(systemdUnitSpec{
		Name:             "superwisdom-sample.service",
		Description:      "Sample Service",
		WorkingDirectory: "/opt/superwisdom/sample/app",
		Executable:       "/opt/superwisdom/sample/app/bin/sample",
		Arguments:        []string{"--port", "1234", "--name", "hello world", `quote"x`, "100%", "--token=$HOME"},
		Environment: map[string]string{
			"ZETA":        "last",
			"ALPHA":       "one two",
			"SWP_LOG_DIR": "/opt/superwisdom/sample/logs",
			"LITERAL":     "$HOME",
		},
		TimeoutStopSec: 42,
		User:           "svc-user",
		Group:          "svc-group",
	})
	if err != nil {
		t.Fatalf("buildSystemdUnit() error = %v", err)
	}
	unit := string(data)
	for _, want := range []string{
		"[Unit]\n",
		"Description=Sample Service",
		"WorkingDirectory=/opt/superwisdom/sample/app",
		`ExecStart=/opt/superwisdom/sample/app/bin/sample --port 1234 --name "hello world" "quote\"x" 100%% --token=$$HOME`,
		`Environment="ALPHA=one two"`,
		`Environment="LITERAL=$HOME"`,
		`Environment="SWP_LOG_DIR=/opt/superwisdom/sample/logs"`,
		`Environment="ZETA=last"`,
		"Restart=on-failure",
		"RestartSec=2",
		"TimeoutStopSec=42",
		"User=svc-user",
		"Group=svc-group",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q:\n%s", want, unit)
		}
	}
	if strings.Index(unit, `Environment="ALPHA`) > strings.Index(unit, `Environment="ZETA`) {
		t.Fatalf("environment is not sorted:\n%s", unit)
	}
	if strings.Contains(unit, "untrusted") {
		t.Fatalf("unit contains an unchecked environment value:\n%s", unit)
	}
}

func TestSystemdExecArgumentEscapesDollarOnlyForExecStart(t *testing.T) {
	if got := systemdExecArgument("--token=$HOME"); got != "--token=$$HOME" {
		t.Fatalf("exec argument = %q, want literal dollar", got)
	}
	if got := systemdExecArgument("price is $5"); got != `"price is $$5"` {
		t.Fatalf("quoted exec argument = %q", got)
	}
	if got := systemdArgument("--token=$HOME"); got != "--token=$HOME" {
		t.Fatalf("non-exec argument = %q, systemd does not expand it", got)
	}
}

func TestBuildSystemdUnitOmitsEmptyUserAndGroup(t *testing.T) {
	data, err := buildSystemdUnit(systemdUnitSpec{
		Name:       "superwisdom-sample.service",
		Executable: "/opt/superwisdom/sample/app/sample",
	})
	if err != nil {
		t.Fatal(err)
	}
	unit := string(data)
	if strings.Contains(unit, "User=") || strings.Contains(unit, "Group=") {
		t.Fatalf("empty user/group wrote directives:\n%s", unit)
	}
	if !strings.Contains(unit, "TimeoutStopSec=5") {
		t.Fatalf("default TimeoutStopSec is not 5:\n%s", unit)
	}
}

func TestSystemdConfigureWritesUnitAndEnablesFirstInstall(t *testing.T) {
	fixture := newInstallerFixture(t, true)
	if err := fixture.installer.Configure(context.Background(), fixture.spec); err != nil {
		t.Fatalf("Configure() error = %v", err)
	}
	unitPath := filepath.Join(fixture.unitDir, fixture.spec.ServiceName)
	data, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(data)
	appRoot := systemdEscape(filepath.Join(fixture.spec.InstallRoot, "app"))
	executable := systemdEscape(filepath.Join(fixture.spec.InstallRoot, "app", "bin", "sample"))
	for _, want := range []string{
		"WorkingDirectory=",
		appRoot,
		"ExecStart=",
		executable,
		`Environment="SWP_LOG_DIR=`,
		"logs",
		"User=svc-user",
		"TimeoutStopSec=42",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q:\n%s", want, unit)
		}
	}
	joined := strings.Join(fixture.commands, "\n")
	if !strings.Contains(joined, "systemctl daemon-reload") {
		t.Fatalf("commands = %v", fixture.commands)
	}
	if !strings.Contains(joined, "systemctl enable "+fixture.spec.ServiceName) {
		t.Fatalf("first install did not enable the unit: %v", fixture.commands)
	}
}

func TestSystemdConfigureUpgradeDoesNotEnable(t *testing.T) {
	fixture := newInstallerFixture(t, false)
	if err := fixture.installer.Configure(context.Background(), fixture.spec); err != nil {
		t.Fatalf("Configure() error = %v", err)
	}
	if strings.Contains(strings.Join(fixture.commands, "\n"), "systemctl enable") {
		t.Fatalf("upgrade enabled the unit: %v", fixture.commands)
	}
}

func TestSystemdBackupAndRestore(t *testing.T) {
	fixture := newInstallerFixture(t, false)
	unitPath := filepath.Join(fixture.unitDir, fixture.spec.ServiceName)
	original := "[Unit]\nDescription=old\n"
	if err := os.WriteFile(unitPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	backupPath, err := fixture.installer.Backup(fixture.record, fixture.spec)
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	if backupPath == "" {
		t.Fatal("Backup() returned no path for an existing unit")
	}
	if err := os.WriteFile(unitPath, []byte("[Unit]\nDescription=new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture.commands = nil
	if err := fixture.installer.Restore(context.Background(), fixture.spec, backupPath); err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	restored, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != original {
		t.Fatalf("restored unit = %q", restored)
	}
	if !strings.Contains(strings.Join(fixture.commands, "\n"), "systemctl daemon-reload") {
		t.Fatalf("restore did not run daemon-reload: %v", fixture.commands)
	}
}

func TestSystemdBackupRecordsMissingUnitAndRestoreRemovesIt(t *testing.T) {
	fixture := newInstallerFixture(t, false)
	backupPath, err := fixture.installer.Backup(fixture.record, fixture.spec)
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	if backupPath == "" {
		t.Fatal("Backup() returned no path when the unit was absent")
	}
	unitPath := filepath.Join(fixture.unitDir, fixture.spec.ServiceName)
	if err := os.WriteFile(unitPath, []byte("[Unit]\nDescription=new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fixture.installer.Restore(context.Background(), fixture.spec, backupPath); err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatalf("restore left the unit in place: %v", err)
	}
}

func TestSystemdBackupSkipsFirstInstall(t *testing.T) {
	fixture := newInstallerFixture(t, true)
	backupPath, err := fixture.installer.Backup(fixture.record, fixture.spec)
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	if backupPath != "" {
		t.Fatalf("first install created a backup path: %q", backupPath)
	}
}

func TestSystemdUninstallDisablesAndRemovesUnit(t *testing.T) {
	fixture := newInstallerFixture(t, false)
	unitPath := filepath.Join(fixture.unitDir, fixture.spec.ServiceName)
	if err := os.WriteFile(unitPath, []byte("[Unit]\nDescription=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fixture.installer.Uninstall(context.Background(), fixture.spec); err != nil {
		t.Fatalf("Uninstall() error = %v", err)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatalf("unit still exists: %v", err)
	}
	joined := strings.Join(fixture.commands, "\n")
	if !strings.Contains(joined, "systemctl disable --now "+fixture.spec.ServiceName) {
		t.Fatalf("uninstall did not disable the unit: %v", fixture.commands)
	}
	if !strings.Contains(joined, "systemctl daemon-reload") {
		t.Fatalf("uninstall did not reload systemd: %v", fixture.commands)
	}
}
