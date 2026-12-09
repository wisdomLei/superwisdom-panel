//go:build !windows && !linux

package control

import (
	"context"
	"errors"
	"time"
)

const unavailableMessage = "service control is not available on this platform"

type unsupportedManager struct{}

func defaultPrefix() string {
	return "SuperWisdom."
}

func newPlatformManager(_ string) Manager {
	return unsupportedManager{}
}

func (unsupportedManager) Available() bool {
	return false
}

func (unsupportedManager) Status(_ context.Context, _ string) Status {
	return Status{
		State:     "unavailable",
		Available: false,
		Error:     unavailableMessage,
	}
}

func (unsupportedManager) Execute(_ context.Context, _ string, _ Action, _ time.Duration) (Status, error) {
	return Status{}, errors.New(unavailableMessage)
}

func (unsupportedManager) Delete(_ context.Context, _ string) error {
	return errors.New(unavailableMessage)
}
