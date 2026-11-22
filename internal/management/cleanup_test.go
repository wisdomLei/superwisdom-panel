package management

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanupLogsTruncatesVisibleFilesOnly(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	root := filepath.Join(f.project, "logs")
	now := time.Now()
	files := map[string]string{
		"service.log":     "log",
		"service.err.log": "err",
		"service.out.log": "out",
		"notes.txt":       "txt",
		"events.jsonl":    "json",
	}
	for name, content := range files {
		writeLog(t, filepath.Join(root, name), content, now)
	}
	binary := filepath.Join(root, "native.exe")
	if err := os.WriteFile(binary, []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}

	plan, err := f.manager.PlanLogCleanup(context.Background(), "sample-app")
	if err != nil {
		t.Fatalf("PlanLogCleanup() error = %v", err)
	}
	if !plan.Declared || len(plan.Files) != len(files) {
		t.Fatalf("plan = %#v", plan)
	}

	result, err := f.manager.CleanupLogs(context.Background(), "sample-app")
	if err != nil {
		t.Fatalf("CleanupLogs() error = %v", err)
	}
	if result.Requested != len(files) || result.Cleared != len(files) {
		t.Fatalf("result = %#v", result)
	}
	for name := range files {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != 0 {
			t.Fatalf("%s size = %d, want 0", name, info.Size())
		}
	}
	info, err := os.Stat(binary)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 {
		t.Fatal("non-log file was truncated")
	}
}

func TestCleanupLogsSkipsLockedFiles(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	root := filepath.Join(f.project, "logs")
	now := time.Now()
	writeLog(t, filepath.Join(root, "locked.log"), "locked", now)
	writeLog(t, filepath.Join(root, "free.log"), "free", now)

	f.manager.truncateFile = func(path string) error {
		if strings.HasSuffix(path, "locked.log") {
			return &os.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
		}
		file, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		defer file.Close()
		return file.Truncate(0)
	}
	defer func() { f.manager.truncateFile = nil }()

	result, err := f.manager.CleanupLogs(context.Background(), "sample-app")
	if err != nil {
		t.Fatalf("CleanupLogs() error = %v", err)
	}
	if result.Cleared != 1 || len(result.Skipped) != 1 || result.Skipped[0].Reason != "locked" {
		t.Fatalf("result = %#v", result)
	}
}

func TestCleanupLogsBlocksDuringUninstall(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	writeLog(t, filepath.Join(f.project, "logs", "service.log"), "log", time.Now())
	if err := f.manager.saveOperation(&operationRecord{
		Version:   1,
		ID:        "sample-app",
		State:     OperationAttempted,
		Directory: f.project,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.CleanupLogs(context.Background(), "sample-app"); managementCode(err) != "cleanup_blocked" {
		t.Fatalf("CleanupLogs() error = %v", err)
	}
}

func TestPlanLogCleanupUndeclared(t *testing.T) {
	f := newFixture(t)
	plan, err := f.manager.PlanLogCleanup(context.Background(), "sample-app")
	if err != nil {
		t.Fatalf("PlanLogCleanup() error = %v", err)
	}
	if plan.Declared || len(plan.Files) != 0 {
		t.Fatalf("plan = %#v", plan)
	}
	result, err := f.manager.CleanupLogs(context.Background(), "sample-app")
	if err != nil {
		t.Fatalf("CleanupLogs() error = %v", err)
	}
	if result.Requested != 0 || result.Cleared != 0 {
		t.Fatalf("result = %#v", result)
	}
}

func managementCode(err error) string {
	var item *Error
	if errors.As(err, &item) {
		return item.Code
	}
	return ""
}
