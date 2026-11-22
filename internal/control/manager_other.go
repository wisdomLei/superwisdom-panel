//go:build !windows

package control

import (
	"context"
	"errors"
	"time"
)

type unsupportedManager struct{}

func newPlatformManager() Manager {
	return unsupportedManager{}
}

func (unsupportedManager) Available() bool {
	return false
}

func (unsupportedManager) Status(_ context.Context, _ string) Status {
	return Status{
		State:     "unavailable",
		Available: false,
		Error:     "Windows service control is only available on Windows",
	}
}

func (unsupportedManager) Execute(_ context.Context, _ string, _ Action, _ time.Duration) (Status, error) {
	return Status{}, errors.New("Windows service control is only available on Windows")
}

func (unsupportedManager) Delete(_ context.Context, _ string) error {
	return errors.New("Windows service control is only available on Windows")
}
