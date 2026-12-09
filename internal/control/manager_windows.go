//go:build windows

package control

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type windowsManager struct {
	prefix string
}

func defaultPrefix() string {
	return "SuperWisdom."
}

func newPlatformManager(prefix string) Manager {
	if prefix == "" {
		prefix = defaultPrefix()
	}
	return windowsManager{prefix: prefix}
}

func (windowsManager) Available() bool {
	return true
}

func (windowsManager) Status(_ context.Context, serviceName string) Status {
	status, err := queryStatus(serviceName)
	if err != nil {
		return Status{
			State:     "unavailable",
			Available: false,
			Error:     friendlyWindowsError(err),
			Missing:   errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST),
		}
	}
	return status
}

func (m windowsManager) Execute(ctx context.Context, serviceName string, action Action, timeout time.Duration) (Status, error) {
	if !strings.HasPrefix(serviceName, m.prefix) {
		return Status{}, fmt.Errorf("refusing to control a service outside the %s* namespace", m.prefix)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	connection, err := mgr.Connect()
	if err != nil {
		return Status{}, fmt.Errorf("connect to Windows service manager: %w", err)
	}
	defer connection.Disconnect()

	service, err := connection.OpenService(serviceName)
	if err != nil {
		return Status{}, fmt.Errorf("open Windows service %s: %w", serviceName, err)
	}
	defer service.Close()

	switch action {
	case ActionStart:
		if err := ensureRunning(ctx, service); err != nil {
			return statusAfterFailure(serviceName, err), err
		}
	case ActionStop:
		if err := ensureStopped(ctx, service); err != nil {
			return statusAfterFailure(serviceName, err), err
		}
	case ActionRestart:
		if err := ensureRunning(ctx, service); err != nil {
			return statusAfterFailure(serviceName, err), err
		}
		if err := ensureStopped(ctx, service); err != nil {
			return statusAfterFailure(serviceName, err), err
		}
		if err := ensureRunning(ctx, service); err != nil {
			return statusAfterFailure(serviceName, err), err
		}
	default:
		return Status{}, fmt.Errorf("unsupported action %q", action)
	}

	status, err := currentStatus(service)
	if err != nil {
		return Status{}, fmt.Errorf("query Windows service after %s: %w", action, err)
	}
	return status, nil
}

func (m windowsManager) Delete(_ context.Context, serviceName string) error {
	if !strings.HasPrefix(serviceName, m.prefix) {
		return fmt.Errorf("refusing to delete a service outside the %s* namespace", m.prefix)
	}
	connection, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to Windows service manager: %w", err)
	}
	defer connection.Disconnect()

	service, err := connection.OpenService(serviceName)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return fmt.Errorf("%w: %s", ErrServiceNotFound, serviceName)
		}
		return fmt.Errorf("open Windows service %s: %w", serviceName, err)
	}
	defer service.Close()

	if err := service.Delete(); err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return fmt.Errorf("%w: %s", ErrServiceNotFound, serviceName)
		}
		return fmt.Errorf("delete Windows service %s: %w", serviceName, err)
	}
	return nil
}

func queryStatus(serviceName string) (Status, error) {
	connection, err := mgr.Connect()
	if err != nil {
		return Status{}, err
	}
	defer connection.Disconnect()

	service, err := connection.OpenService(serviceName)
	if err != nil {
		return Status{}, err
	}
	defer service.Close()
	return currentStatus(service)
}

func currentStatus(service *mgr.Service) (Status, error) {
	status, err := service.Query()
	if err != nil {
		return Status{}, err
	}
	return Status{
		State:     serviceStateName(status.State),
		PID:       status.ProcessId,
		Available: true,
	}, nil
}

func ensureRunning(ctx context.Context, service *mgr.Service) error {
	status, err := service.Query()
	if err != nil {
		return err
	}
	switch status.State {
	case svc.Running:
		return nil
	case svc.StartPending, svc.ContinuePending:
		_, err = waitForState(ctx, service, svc.Running)
		return err
	case svc.Stopped, svc.StopPending:
		if status.State == svc.StopPending {
			if _, err := waitForState(ctx, service, svc.Stopped); err != nil {
				return err
			}
		}
		if err := service.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return fmt.Errorf("start service: %w", err)
		}
		_, err = waitForState(ctx, service, svc.Running)
		return err
	case svc.Paused, svc.PausePending:
		return errors.New("service is paused and cannot be started")
	default:
		return fmt.Errorf("service is in state %s", serviceStateName(status.State))
	}
}

func ensureStopped(ctx context.Context, service *mgr.Service) error {
	status, err := service.Query()
	if err != nil {
		return err
	}
	switch status.State {
	case svc.Stopped:
		return nil
	case svc.StopPending:
		_, err = waitForState(ctx, service, svc.Stopped)
		return err
	case svc.Running, svc.Paused:
		if _, err := service.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return fmt.Errorf("stop service: %w", err)
		}
		_, err = waitForState(ctx, service, svc.Stopped)
		return err
	case svc.StartPending, svc.ContinuePending:
		if _, err := waitForState(ctx, service, svc.Running); err != nil {
			return err
		}
		return ensureStopped(ctx, service)
	default:
		return fmt.Errorf("service is in state %s", serviceStateName(status.State))
	}
}

func waitForState(ctx context.Context, service *mgr.Service, wanted svc.State) (svc.Status, error) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		status, err := service.Query()
		if err != nil {
			return svc.Status{}, err
		}
		if status.State == wanted {
			return status, nil
		}
		if isTerminalFailure(status.State, wanted) {
			return status, fmt.Errorf("service entered state %s while waiting for %s", serviceStateName(status.State), serviceStateName(wanted))
		}
		select {
		case <-ctx.Done():
			return status, fmt.Errorf("wait for service state %s: %w", serviceStateName(wanted), ctx.Err())
		case <-ticker.C:
		}
	}
}

func isTerminalFailure(actual, wanted svc.State) bool {
	if wanted == svc.Running {
		return actual == svc.Stopped
	}
	if wanted == svc.Stopped {
		return false
	}
	return false
}

func statusAfterFailure(serviceName string, _ error) Status {
	status, err := queryStatus(serviceName)
	if err != nil {
		return Status{State: "unknown", Available: false, Error: friendlyWindowsError(err)}
	}
	return status
}

func serviceStateName(state svc.State) string {
	switch state {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "starting"
	case svc.StopPending:
		return "stopping"
	case svc.Running:
		return "running"
	case svc.ContinuePending:
		return "resuming"
	case svc.PausePending:
		return "pausing"
	case svc.Paused:
		return "paused"
	default:
		return "unknown"
	}
}

func friendlyWindowsError(err error) string {
	switch {
	case errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		return "Windows service not found"
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return "access denied; SuperWisdom panel needs permission to query the service"
	default:
		return err.Error()
	}
}
