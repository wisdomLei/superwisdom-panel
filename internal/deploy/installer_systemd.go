package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// defaultSystemdUnitDir is where the panel writes SuperWisdom-managed units.
const defaultSystemdUnitDir = "/etc/systemd/system"

// systemdServiceBackup records the unit that existed before a deployment so a
// failed deployment can restore it (or remove a unit that did not exist).
type systemdServiceBackup struct {
	Unit    string `json:"unit"`
	Existed bool   `json:"existed"`
	Content string `json:"content,omitempty"`
}

// systemdInstaller writes a systemd unit for the service. Starting the service
// is still done by control.Manager, so the deployment steps stay identical on
// both platforms.
type systemdInstaller struct {
	manager *Manager
}

func (i *systemdInstaller) unitDir() string {
	if dir := strings.TrimSpace(i.manager.systemdUnitDir); dir != "" {
		return dir
	}
	return defaultSystemdUnitDir
}

func (i *systemdInstaller) unitPath(unit string) string {
	return filepath.Join(i.unitDir(), unit)
}

func (i *systemdInstaller) Backup(record jobRecord, spec installSpec) (string, error) {
	if record.FirstInstall {
		return "", nil
	}
	backup := systemdServiceBackup{Unit: spec.ServiceName}
	data, err := os.ReadFile(i.unitPath(spec.ServiceName))
	switch {
	case err == nil:
		backup.Existed = true
		backup.Content = string(data)
	case errors.Is(err, os.ErrNotExist):
	default:
		return "", fmt.Errorf("读取现有 systemd unit：%w", err)
	}
	encoded, err := json.MarshalIndent(backup, "", "  ")
	if err != nil {
		return "", fmt.Errorf("编码 systemd unit 备份：%w", err)
	}
	encoded = append(encoded, '\n')
	destination := filepath.Join(record.InstallRoot, "config", "service-backup-"+record.ID+".unit.json")
	if err := writeFileAtomic(destination, encoded, 0o600); err != nil {
		return "", fmt.Errorf("备份 systemd unit：%w", err)
	}
	return destination, nil
}

func (i *systemdInstaller) Configure(ctx context.Context, spec installSpec) error {
	m := i.manager
	data, err := buildSystemdUnit(systemdUnitSpec{
		Name:             spec.ServiceName,
		Description:      firstNonEmpty(spec.Release.Description, spec.Release.Name, spec.ServiceName),
		WorkingDirectory: systemdWorkingDirectory(spec.InstallRoot, spec.Release),
		Executable:       systemdExecutable(spec.InstallRoot, spec.Release),
		Arguments:        spec.Release.Service.Arguments,
		Environment:      systemdEnvironment(spec.InstallRoot, spec.Release),
		TimeoutStopSec:   maxInt(5, StartTimeoutSeconds(spec.Release)),
		User:             m.serviceUser,
		Group:            m.serviceGroup,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(i.unitDir(), 0o755); err != nil {
		return fmt.Errorf("创建 systemd unit 目录：%w", err)
	}
	if err := writeFileAtomic(i.unitPath(spec.ServiceName), data, 0o644); err != nil {
		return fmt.Errorf("写入 systemd unit：%w", err)
	}
	if _, err := m.runCommand(ctx, "systemctl", "", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload：%w", err)
	}
	if spec.FirstInstall {
		if _, err := m.runCommand(ctx, "systemctl", "", "enable", spec.ServiceName); err != nil {
			return fmt.Errorf("systemctl enable %s：%w", spec.ServiceName, err)
		}
	}
	return nil
}

func (i *systemdInstaller) Restore(ctx context.Context, spec installSpec, backupPath string) error {
	m := i.manager
	data, err := os.ReadFile(backupPath)
	if err != nil {
		return fmt.Errorf("读取 systemd unit 备份：%w", err)
	}
	var backup systemdServiceBackup
	if err := json.Unmarshal(data, &backup); err != nil {
		return fmt.Errorf("解析 systemd unit 备份：%w", err)
	}
	unit := spec.ServiceName
	if strings.TrimSpace(backup.Unit) != "" {
		unit = backup.Unit
	}
	if backup.Existed {
		if err := os.MkdirAll(i.unitDir(), 0o755); err != nil {
			return fmt.Errorf("创建 systemd unit 目录：%w", err)
		}
		if err := writeFileAtomic(i.unitPath(unit), []byte(backup.Content), 0o644); err != nil {
			return fmt.Errorf("恢复 systemd unit：%w", err)
		}
	} else {
		_, _ = m.runCommand(ctx, "systemctl", "", "disable", "--now", unit)
		if err := os.Remove(i.unitPath(unit)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("移除本次安装的 systemd unit：%w", err)
		}
	}
	if _, err := m.runCommand(ctx, "systemctl", "", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload：%w", err)
	}
	return nil
}

func (i *systemdInstaller) Uninstall(ctx context.Context, spec installSpec) error {
	m := i.manager
	if !m.control.Status(ctx, spec.ServiceName).Missing {
		_, _ = m.runCommand(ctx, "systemctl", "", "disable", "--now", spec.ServiceName)
	}
	if err := os.Remove(i.unitPath(spec.ServiceName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("移除 systemd unit：%w", err)
	}
	if _, err := m.runCommand(ctx, "systemctl", "", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload：%w", err)
	}
	return nil
}

func systemdWorkingDirectory(installRoot string, release Release) string {
	root := filepath.Join(installRoot, "app")
	working := cleanRelative(release.Service.WorkingDirectory)
	if working == "" || working == "." {
		return root
	}
	return filepath.Join(root, filepath.FromSlash(working))
}

func systemdExecutable(installRoot string, release Release) string {
	return filepath.Join(
		installRoot,
		"app",
		filepath.FromSlash(cleanRelative(release.Service.Entrypoint)),
	)
}

func systemdEnvironment(installRoot string, release Release) map[string]string {
	environment := make(map[string]string, len(release.Service.Environment)+1)
	for name, value := range release.Service.Environment {
		if strings.EqualFold(name, reservedLogEnvironment) {
			continue
		}
		environment[name] = value
	}
	environment[reservedLogEnvironment] = filepath.Join(installRoot, "logs")
	return environment
}

type systemdUnitSpec struct {
	Name             string
	Description      string
	WorkingDirectory string
	Executable       string
	Arguments        []string
	Environment      map[string]string
	TimeoutStopSec   int
	Restart          string
	RestartSec       int
	User             string
	Group            string
}

// buildSystemdUnit renders a deterministic unit file. systemd treats '%' as a
// specifier and splits ExecStart on whitespace, so arguments are escaped
// before they are written.
func buildSystemdUnit(spec systemdUnitSpec) ([]byte, error) {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return nil, errors.New("systemd unit name is required")
	}
	executable := strings.TrimSpace(spec.Executable)
	if executable == "" {
		return nil, errors.New("systemd ExecStart path is required")
	}
	restart := spec.Restart
	if restart == "" {
		restart = "on-failure"
	}
	restartSec := spec.RestartSec
	if restartSec <= 0 {
		restartSec = 2
	}
	stopTimeout := spec.TimeoutStopSec
	if stopTimeout <= 0 {
		stopTimeout = 5
	}

	var builder strings.Builder
	builder.WriteString("[Unit]\n")
	builder.WriteString("Description=" + systemdValue(firstNonEmpty(spec.Description, name)) + "\n")
	builder.WriteString("After=network.target\n")
	builder.WriteString("\n[Service]\n")
	builder.WriteString("Type=simple\n")
	if spec.WorkingDirectory != "" {
		builder.WriteString("WorkingDirectory=" + systemdArgument(spec.WorkingDirectory) + "\n")
	}
	command := systemdExecArgument(executable)
	for _, argument := range spec.Arguments {
		command += " " + systemdExecArgument(argument)
	}
	builder.WriteString("ExecStart=" + command + "\n")
	for _, envName := range sortedEnvironmentNames(spec.Environment) {
		builder.WriteString("Environment=" + systemdQuote(envName+"="+spec.Environment[envName]) + "\n")
	}
	builder.WriteString("Restart=" + restart + "\n")
	builder.WriteString(fmt.Sprintf("RestartSec=%d\n", restartSec))
	builder.WriteString(fmt.Sprintf("TimeoutStopSec=%d\n", stopTimeout))
	if user := strings.TrimSpace(spec.User); user != "" {
		builder.WriteString("User=" + systemdValue(user) + "\n")
	}
	if group := strings.TrimSpace(spec.Group); group != "" {
		builder.WriteString("Group=" + systemdValue(group) + "\n")
	}
	builder.WriteString("\n[Install]\n")
	builder.WriteString("WantedBy=multi-user.target\n")
	return []byte(builder.String()), nil
}

func sortedEnvironmentNames(environment map[string]string) []string {
	names := make([]string, 0, len(environment))
	for name := range environment {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// systemdArgument escapes a single argument for directives that do not expand
// environment variables, such as WorkingDirectory. Plain values stay unquoted
// so generated units remain readable.
func systemdArgument(value string) string {
	escaped := systemdEscape(value)
	if strings.ContainsAny(value, " \t\"'\\") || escaped == "" {
		return `"` + escaped + `"`
	}
	return escaped
}

// systemdExecArgument escapes an ExecStart command or argument. systemd
// expands $VAR and ${VAR} on ExecStart, replacing unknown variables with an
// empty string, so a literal $ must be doubled.
func systemdExecArgument(value string) string {
	escaped := strings.ReplaceAll(systemdEscape(value), "$", "$$")
	if strings.ContainsAny(value, " \t\"'\\") || escaped == "" {
		return `"` + escaped + `"`
	}
	return escaped
}

// systemdValue escapes a directive value that is not split on whitespace.
func systemdValue(value string) string {
	return systemdEscape(value)
}

func systemdQuote(value string) string {
	return `"` + systemdEscape(value) + `"`
}

func systemdEscape(value string) string {
	var builder strings.Builder
	for _, character := range value {
		switch character {
		case '%':
			builder.WriteString("%%")
		case '\\':
			builder.WriteString(`\\`)
		case '"':
			builder.WriteString(`\"`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteRune(character)
		}
	}
	return builder.String()
}
