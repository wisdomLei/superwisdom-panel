package control

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrServiceNotFound = errors.New("service not found")

type Action string

const (
	ActionStart   Action = "start"
	ActionStop    Action = "stop"
	ActionRestart Action = "restart"
)

func ParseAction(value string) (Action, error) {
	switch Action(value) {
	case ActionStart, ActionStop, ActionRestart:
		return Action(value), nil
	default:
		return "", fmt.Errorf("unsupported action %q", value)
	}
}

type Status struct {
	State     string `json:"state"`
	PID       uint32 `json:"pid,omitempty"`
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"`
	Missing   bool   `json:"-"`
	// Failed is set when the service manager reports a failed unit.
	Failed   bool   `json:"-"`
	SubState string `json:"-"`
	Result   string `json:"-"`
}

type Manager interface {
	Available() bool
	Status(ctx context.Context, serviceName string) Status
	Execute(ctx context.Context, serviceName string, action Action, timeout time.Duration) (Status, error)
	Delete(ctx context.Context, serviceName string) error
}

// Options configures the platform service manager.
type Options struct {
	// Prefix restricts controllable service names. Empty means the platform
	// default: "SuperWisdom." on Windows and "superwisdom-" on Linux.
	Prefix string
}

// DefaultPrefix returns the default service name prefix for this platform.
func DefaultPrefix() string {
	return defaultPrefix()
}

func NewManager(options Options) Manager {
	return newPlatformManager(options.Prefix)
}
