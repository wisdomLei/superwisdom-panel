//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	linuxEtcDir   = "/etc/superwisdom"
	linuxStateDir = "/var/lib/superwisdom"
)

func defaultServicesDir() string {
	if value := strings.TrimSpace(os.Getenv("SWP_SERVICES_DIR")); value != "" {
		return value
	}
	return filepath.Join(linuxEtcDir, "services.d")
}

func defaultAuditPath() string {
	return filepath.Join(linuxStateDir, "audit", "actions.jsonl")
}

func defaultSuperWisdomDataDir() string {
	return linuxStateDir
}

func defaultProtectedServices() string {
	return "superwisdom-panel.service,superwisdom-nginx.service"
}

func defaultServicePrefix() string {
	return "superwisdom-"
}

func defaultDeployRoot() string {
	return "/opt/superwisdom/apps"
}

// deploymentConfigured ties deployment to control and a deploy root on Linux.
// WinSW is irrelevant here: systemd units need no fixed wrapper executable.
func deploymentConfigured(cfg options) bool {
	return cfg.controlEnabled && strings.TrimSpace(cfg.deployRoot) != ""
}

func deploymentProblem(cfg options) string {
	if strings.TrimSpace(cfg.deployRoot) == "" {
		return "deployment requires -deploy-root"
	}
	return ""
}
