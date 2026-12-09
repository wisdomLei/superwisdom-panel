//go:build linux

package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// commandRunner runs a program without a shell. Tests inject a fake.
type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

const defaultUnitDir = "/etc/systemd/system"

type linuxManager struct {
	prefix   string
	run      commandRunner
	unitDir  string
	pollWait time.Duration
}

func defaultPrefix() string {
	return "superwisdom-"
}

func newPlatformManager(prefix string) Manager {
	if prefix == "" {
		prefix = defaultPrefix()
	}
	return linuxManager{
		prefix:   prefix,
		run:      runCommand,
		unitDir:  defaultUnitDir,
		pollWait: 500 * time.Millisecond,
	}
}

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, name, args...)
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return output, fmt.Errorf("%w: %s", err, message)
		}
		return output, err
	}
	return output, nil
}

func (linuxManager) Available() bool {
	return true
}

func (m linuxManager) Status(ctx context.Context, unit string) Status {
	output, err := m.run(ctx, "systemctl", "--no-pager", "--quiet", "show", unit,
		"--property=LoadState,ActiveState,SubState,MainPID,Result")
	if err != nil {
		return Status{State: "unknown", Available: true, Error: err.Error()}
	}
	properties := parseSystemctlShow(string(output))
	status := Status{
		State:     "stopped",
		Available: true,
		SubState:  properties["SubState"],
		Result:    properties["Result"],
	}
	if properties["LoadState"] == "not-found" {
		status.Missing = true
	}
	switch properties["ActiveState"] {
	case "active":
		status.State = "running"
	case "failed":
		status.Failed = true
	}
	if pid, parseErr := strconv.ParseUint(properties["MainPID"], 10, 32); parseErr == nil {
		status.PID = uint32(pid)
	}
	return status
}

func (m linuxManager) Execute(ctx context.Context, unit string, action Action, timeout time.Duration) (Status, error) {
	if !m.validUnit(unit) {
		return Status{}, fmt.Errorf("refusing to control a unit outside the %s*.service namespace", m.prefix)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	verb, err := systemctlVerb(action)
	if err != nil {
		return Status{}, err
	}
	if _, err := m.run(ctx, "systemctl", "--no-pager", "--quiet", verb, unit); err != nil {
		return Status{State: "unknown", Available: true, Error: err.Error()},
			fmt.Errorf("systemctl %s %s: %w", verb, unit, err)
	}

	waitFor := "running"
	if action == ActionStop {
		waitFor = "stopped"
	}
	return m.waitForState(ctx, unit, waitFor)
}

func (m linuxManager) Delete(ctx context.Context, unit string) error {
	if !m.validUnit(unit) {
		return fmt.Errorf("refusing to delete a unit outside the %s*.service namespace", m.prefix)
	}
	if m.Status(ctx, unit).Missing {
		return nil
	}
	if _, err := m.run(ctx, "systemctl", "--no-pager", "--quiet", "disable", "--now", unit); err != nil {
		if m.Status(ctx, unit).Missing {
			return nil
		}
		return fmt.Errorf("disable unit %s: %w", unit, err)
	}
	if err := os.Remove(filepath.Join(m.unitDir, unit)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove unit file %s: %w", unit, err)
	}
	if _, err := m.run(ctx, "systemctl", "--no-pager", "--quiet", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w", err)
	}
	return nil
}

func (m linuxManager) validUnit(unit string) bool {
	if strings.ContainsAny(unit, `/\`) {
		return false
	}
	return strings.HasPrefix(unit, m.prefix) && strings.HasSuffix(unit, ".service")
}

func (m linuxManager) waitForState(ctx context.Context, unit, wanted string) (Status, error) {
	interval := m.pollWait
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		status := m.Status(ctx, unit)
		if status.Failed {
			return status, fmt.Errorf("unit %s entered failed state (%s)", unit, failureDetail(status))
		}
		if status.State == wanted {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return status, fmt.Errorf("wait for unit %s to be %s: %w", unit, wanted, ctx.Err())
		case <-ticker.C:
		}
	}
}

func failureDetail(status Status) string {
	parts := make([]string, 0, 2)
	if status.SubState != "" {
		parts = append(parts, "sub="+status.SubState)
	}
	if status.Result != "" && status.Result != "success" {
		parts = append(parts, "result="+status.Result)
	}
	if len(parts) == 0 {
		return "failed"
	}
	return strings.Join(parts, ", ")
}

func systemctlVerb(action Action) (string, error) {
	switch action {
	case ActionStart:
		return "start", nil
	case ActionStop:
		return "stop", nil
	case ActionRestart:
		return "restart", nil
	default:
		return "", fmt.Errorf("unsupported action %q", action)
	}
}

func parseSystemctlShow(output string) map[string]string {
	properties := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		properties[key] = value
	}
	return properties
}
