//go:build linux

package control

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

type fakeSystemctl struct {
	state       string
	failOnStart bool
	calls       []string
}

func (f *fakeSystemctl) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	for _, arg := range args {
		switch arg {
		case "start", "restart":
			if f.failOnStart {
				f.state = "failed"
			} else {
				f.state = "running"
			}
			return nil, nil
		case "stop":
			f.state = "stopped"
			return nil, nil
		}
	}
	if !containsArg(args, "show") {
		return nil, fmt.Errorf("unexpected command: %s %s", name, strings.Join(args, " "))
	}
	switch f.state {
	case "running":
		return []byte("LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=4242\nResult=success\n"), nil
	case "failed":
		return []byte("LoadState=loaded\nActiveState=failed\nSubState=failed\nMainPID=0\nResult=exit-code\n"), nil
	case "missing":
		return []byte("LoadState=not-found\nActiveState=inactive\nSubState=dead\nMainPID=0\nResult=success\n"), nil
	default:
		return []byte("LoadState=loaded\nActiveState=inactive\nSubState=dead\nMainPID=0\nResult=success\n"), nil
	}
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func newFakeManager(state string) (linuxManager, *fakeSystemctl) {
	fake := &fakeSystemctl{state: state}
	return linuxManager{
		prefix:   "superwisdom-",
		run:      fake.run,
		unitDir:  "/etc/systemd/system",
		pollWait: time.Millisecond,
	}, fake
}

func TestLinuxStatus(t *testing.T) {
	manager, _ := newFakeManager("running")
	status := manager.Status(context.Background(), "superwisdom-sample.service")
	if status.State != "running" || status.PID != 4242 || !status.Available || status.Missing {
		t.Fatalf("running status = %#v", status)
	}

	manager, _ = newFakeManager("stopped")
	status = manager.Status(context.Background(), "superwisdom-sample.service")
	if status.State != "stopped" || status.PID != 0 || status.Missing {
		t.Fatalf("stopped status = %#v", status)
	}

	manager, _ = newFakeManager("missing")
	status = manager.Status(context.Background(), "superwisdom-sample.service")
	if status.State != "stopped" || !status.Missing {
		t.Fatalf("missing status = %#v", status)
	}
}

func TestLinuxStatusReportsCommandError(t *testing.T) {
	manager := linuxManager{
		prefix: "superwisdom-",
		run: func(context.Context, string, ...string) ([]byte, error) {
			return nil, fmt.Errorf("systemd unavailable")
		},
	}
	status := manager.Status(context.Background(), "superwisdom-sample.service")
	if status.Error == "" || !status.Available || status.State != "unknown" {
		t.Fatalf("error status = %#v", status)
	}
}

func TestLinuxExecuteStartAndStop(t *testing.T) {
	manager, _ := newFakeManager("stopped")
	status, err := manager.Execute(context.Background(), "superwisdom-sample.service", ActionStart, time.Second)
	if err != nil {
		t.Fatalf("start error = %v", err)
	}
	if status.State != "running" {
		t.Fatalf("start status = %#v", status)
	}

	status, err = manager.Execute(context.Background(), "superwisdom-sample.service", ActionStop, time.Second)
	if err != nil {
		t.Fatalf("stop error = %v", err)
	}
	if status.State != "stopped" {
		t.Fatalf("stop status = %#v", status)
	}
}

func TestLinuxExecuteFailsFastOnFailedUnit(t *testing.T) {
	manager, _ := newFakeManager("stopped")
	fake := &fakeSystemctl{state: "stopped", failOnStart: true}
	manager.run = fake.run

	started := time.Now()
	status, err := manager.Execute(context.Background(), "superwisdom-sample.service", ActionStart, 30*time.Second)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("Execute() error = nil for failed unit")
	}
	if !strings.Contains(err.Error(), "failed state") || !strings.Contains(err.Error(), "result=exit-code") {
		t.Fatalf("Execute() error = %v", err)
	}
	if !status.Failed {
		t.Fatalf("status = %#v", status)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("Execute() waited %s instead of failing fast", elapsed)
	}
}

func TestLinuxExecuteRejectsForeignUnit(t *testing.T) {
	manager, _ := newFakeManager("stopped")
	if _, err := manager.Execute(context.Background(), "other-sample.service", ActionStart, time.Second); err == nil {
		t.Fatal("Execute(other) error = nil")
	}
	if _, err := manager.Execute(context.Background(), "superwisdom-../escape.service", ActionStart, time.Second); err == nil {
		t.Fatal("Execute(path traversal) error = nil")
	}
	if err := manager.Delete(context.Background(), "other-sample.service"); err == nil {
		t.Fatal("Delete(other) error = nil")
	}
}

func TestLinuxDeleteMissingUnitSucceeds(t *testing.T) {
	manager, fake := newFakeManager("missing")
	if err := manager.Delete(context.Background(), "superwisdom-sample.service"); err != nil {
		t.Fatalf("Delete(missing) error = %v", err)
	}
	for _, call := range fake.calls {
		if strings.Contains(call, "disable") {
			t.Fatalf("Delete(missing) ran %q", call)
		}
	}
}
