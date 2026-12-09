//go:build !windows && !linux

package deploy

import (
	"context"
	"errors"
)

var errUnsupportedPlatform = errors.New("service installation is not supported on this platform")

// newServiceInstaller returns an unsupported installer on other platforms.
func newServiceInstaller(manager *Manager) serviceInstaller {
	return &unsupportedInstaller{manager: manager}
}

func requiresWinSW() bool {
	return false
}

type unsupportedInstaller struct {
	manager *Manager
}

func (i *unsupportedInstaller) Backup(jobRecord, installSpec) (string, error) {
	return "", nil
}

func (i *unsupportedInstaller) Configure(context.Context, installSpec) error {
	return errUnsupportedPlatform
}

func (i *unsupportedInstaller) Restore(context.Context, installSpec, string) error {
	return errUnsupportedPlatform
}

func (i *unsupportedInstaller) Uninstall(context.Context, installSpec) error {
	return errUnsupportedPlatform
}
