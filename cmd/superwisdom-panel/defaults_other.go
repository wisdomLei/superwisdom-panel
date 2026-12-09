//go:build !windows && !linux

package main

import (
	"os"
	"path/filepath"
	"strings"
)

func defaultServicesDir() string {
	if value := strings.TrimSpace(os.Getenv("SWP_SERVICES_DIR")); value != "" {
		return value
	}
	return filepath.Join(".", "data", "services.d")
}

func defaultAuditPath() string {
	return filepath.Join(".", "data", "audit", "actions.jsonl")
}

func defaultSuperWisdomDataDir() string {
	return filepath.Join(".", "data")
}

func defaultProtectedServices() string {
	return "SuperWisdom.Panel,SuperWisdom.Nginx"
}

func defaultServicePrefix() string {
	return "SuperWisdom."
}
