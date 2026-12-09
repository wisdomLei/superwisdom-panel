//go:build windows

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
	return filepath.Join(defaultSuperWisdomDataDir(), "services.d")
}

func defaultAuditPath() string {
	return filepath.Join(defaultSuperWisdomDataDir(), "audit", "actions.jsonl")
}

func defaultSuperWisdomDataDir() string {
	programData := strings.TrimSpace(os.Getenv("ProgramData"))
	if programData == "" {
		programData = `C:\ProgramData`
	}
	return filepath.Join(programData, "SuperWisdom")
}

func defaultProtectedServices() string {
	return "SuperWisdom.Panel,SuperWisdom.Nginx"
}

func defaultServicePrefix() string {
	return "SuperWisdom."
}
