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
