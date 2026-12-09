package management

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/control"
)

func completedRetirement(t *testing.T, f *fixture) RetiredService {
	t.Helper()
	result, err := f.manager.Uninstall(context.Background(), "sample-app", UninstallRequest{
		ConfirmID: "sample-app",
		Directory: f.project,
		Target:    currentServiceTarget("SuperWisdom.SampleApp"),
	}, "admin", "192.0.2.50")
	if err != nil {
		t.Fatalf("Uninstall() error = %v", err)
	}
	if result.State != OperationCompleted {
		t.Fatalf("uninstall result = %#v", result)
	}
	items, err := f.manager.Retired(context.Background())
	if err != nil {
		t.Fatalf("Retired() error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("retired items = %#v", items)
	}
	return items[0]
}

func deleteRequestFor(item RetiredService) RetiredDeleteRequest {
	return RetiredDeleteRequest{
		ConfirmID:          item.ID,
		QuarantinePath:     item.QuarantinePath,
		ArchivePath:        item.ArchivePath,
		OperationUpdatedAt: item.OperationUpdatedAt,
	}
}

func startRetiredDelete(
	t *testing.T,
	f *fixture,
	item RetiredService,
) RetiredDeletionJob {
	t.Helper()
	job, err := f.manager.StartRetiredDelete(
		context.Background(),
		item.Key,
		deleteRequestFor(item),
		"admin",
		"192.0.2.50",
	)
	if err != nil {
		t.Fatalf("StartRetiredDelete() error = %v", err)
	}
	return job
}

func waitRetiredDelete(t *testing.T, f *fixture, jobID string) RetiredDeletionJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last RetiredDeletionJob
	for time.Now().Before(deadline) {
		job, err := f.manager.RetiredDeletion(context.Background(), jobID)
		if err != nil {
			t.Fatalf("RetiredDeletion() error = %v", err)
		}
		last = job
		switch job.State {
		case RetiredDeleteSucceeded, RetiredDeleteFailed, RetiredDeleteNeedsAttention:
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("retired deletion %s did not finish: %#v", jobID, last)
	return RetiredDeletionJob{}
}

func assertPathMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s still exists: %v", path, err)
	}
}

func assertPathPresent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s is missing: %v", path, err)
	}
}

func waitForAudit(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if strings.Contains(text, `"action":"retired-delete"`) &&
			strings.Contains(text, `"result":"attempted"`) &&
			strings.Contains(text, `"result":"succeeded"`) {
			return text
		}
		time.Sleep(10 * time.Millisecond)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRetiredListsOnlyCompletedRecords(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	if item.ID != "sample-app" || !item.CanDelete || item.Reason != "" {
		t.Fatalf("retired item = %#v", item)
	}
	if item.Deletion != nil {
		t.Fatalf("unexpected deletion = %#v", item.Deletion)
	}
	if item.Size.Status != "available" || item.Size.Bytes == nil || *item.Size.Bytes < 0 {
		t.Fatalf("size = %#v", item.Size)
	}

	orphanDir := filepath.Join(f.root, "_superwisdom-retired", "orphan-20261120T000000Z")
	if err := os.MkdirAll(orphanDir, 0o700); err != nil {
		t.Fatal(err)
	}
	orphanArchive := filepath.Join(f.retiredDir, "orphan-20261120T000000Z.json")
	if err := os.WriteFile(orphanArchive, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	failed := newOperation(
		"failed-service",
		"Failed Service",
		"SuperWisdom.Failed",
		filepath.Join(f.root, "failed-service"),
		filepath.Join(f.servicesDir, "failed-service.json"),
		filepath.Join(f.root, "_superwisdom-retired", "failed-service-20261120T000000Z"),
		filepath.Join(f.retiredDir, "failed-service-20261120T000000Z.json"),
		false,
		f.manager.now().UTC(),
	)
	failed.State = OperationFailed
	if err := f.manager.saveOperation(failed); err != nil {
		t.Fatal(err)
	}

	items, err := f.manager.Retired(context.Background())
	if err != nil {
		t.Fatalf("Retired() error = %v", err)
	}
	if len(items) != 1 || items[0].Key != item.Key {
		t.Fatalf("retired items = %#v", items)
	}
}

func TestRetiredDeleteSucceedsAndAudits(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	job := startRetiredDelete(t, f, item)
	job = waitRetiredDelete(t, f, job.ID)
	if job.State != RetiredDeleteSucceeded {
		t.Fatalf("job state = %#v", job)
	}
	if len(job.Steps) != 6 || job.CompletedAt == nil {
		t.Fatalf("job = %#v", job)
	}
	for _, step := range job.Steps {
		if step.Status != StepSucceeded && step.Status != StepSkipped {
			t.Fatalf("step %s = %#v", step.Name, step)
		}
	}
	assertPathMissing(t, item.QuarantinePath)
	assertPathMissing(t, item.ArchivePath)
	assertPathMissing(t, f.manager.operationPath(item.ID))
	items, err := f.manager.Retired(context.Background())
	if err != nil {
		t.Fatalf("Retired() error = %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("retired items after delete = %#v", items)
	}

	audit := waitForAudit(t, f.auditPath)
	if !strings.Contains(audit, `"message":"隔离目录、归档清单和退役记录已永久删除"`) {
		t.Fatalf("audit log = %s", audit)
	}
}

func TestRetiredDeleteStagingFailureCanRetry(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	f.manager.moveDirectory = func(string, string) error {
		return errors.New("staging volume busy")
	}
	job := startRetiredDelete(t, f, item)
	job = waitRetiredDelete(t, f, job.ID)
	if job.State != RetiredDeleteFailed {
		t.Fatalf("first job = %#v", job)
	}
	if step := deletionStepFromJob(job, RetiredDeleteStepStageDirectory); step.Status != StepFailed {
		t.Fatalf("stage step = %#v", step)
	}
	assertPathPresent(t, item.QuarantinePath)
	assertPathPresent(t, item.ArchivePath)
	assertPathPresent(t, f.manager.operationPath(item.ID))

	f.manager.moveDirectory = nil
	retryItem, err := f.manager.RetiredInfo(context.Background(), item.Key)
	if err != nil {
		t.Fatalf("RetiredInfo() error = %v", err)
	}
	if !retryItem.CanDelete {
		t.Fatalf("retry item = %#v", retryItem)
	}
	retry := startRetiredDelete(t, f, retryItem)
	retry = waitRetiredDelete(t, f, retry.ID)
	if retry.State != RetiredDeleteSucceeded {
		t.Fatalf("retry job = %#v", retry)
	}
	assertPathMissing(t, item.QuarantinePath)
	assertPathMissing(t, item.ArchivePath)
	assertPathMissing(t, f.manager.operationPath(item.ID))
}

func TestRetiredDeleteArchiveFailureCanResume(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	f.manager.removeFile = func(path string) error {
		if strings.EqualFold(path, item.ArchivePath) {
			return errors.New("archive file is locked")
		}
		return os.Remove(path)
	}
	job := startRetiredDelete(t, f, item)
	job = waitRetiredDelete(t, f, job.ID)
	if job.State != RetiredDeleteFailed {
		t.Fatalf("job = %#v", job)
	}
	assertPathMissing(t, item.QuarantinePath)
	assertPathPresent(t, item.ArchivePath)
	assertPathPresent(t, f.manager.operationPath(item.ID))

	f.manager.removeFile = nil
	retryItem, err := f.manager.RetiredInfo(context.Background(), item.Key)
	if err != nil {
		t.Fatalf("RetiredInfo() error = %v", err)
	}
	if !retryItem.CanDelete || !strings.Contains(retryItem.Reason, "隔离目录已删除") {
		t.Fatalf("retry item = %#v", retryItem)
	}
	retry := startRetiredDelete(t, f, retryItem)
	retry = waitRetiredDelete(t, f, retry.ID)
	if retry.State != RetiredDeleteSucceeded {
		t.Fatalf("retry job = %#v", retry)
	}
	assertPathMissing(t, item.ArchivePath)
	assertPathMissing(t, f.manager.operationPath(item.ID))
}

func TestRetiredDeleteStateFailureCanResume(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	statePath := f.manager.operationPath(item.ID)
	f.manager.removeFile = func(path string) error {
		if strings.EqualFold(path, statePath) {
			return errors.New("retired state is locked")
		}
		return os.Remove(path)
	}
	job := startRetiredDelete(t, f, item)
	job = waitRetiredDelete(t, f, job.ID)
	if job.State != RetiredDeleteNeedsAttention {
		t.Fatalf("job = %#v", job)
	}
	assertPathMissing(t, item.QuarantinePath)
	assertPathMissing(t, item.ArchivePath)
	assertPathPresent(t, statePath)

	f.manager.removeFile = nil
	retryItem, err := f.manager.RetiredInfo(context.Background(), item.Key)
	if err != nil {
		t.Fatalf("RetiredInfo() error = %v", err)
	}
	if !retryItem.CanDelete {
		t.Fatalf("retry item = %#v", retryItem)
	}
	retry := startRetiredDelete(t, f, retryItem)
	retry = waitRetiredDelete(t, f, retry.ID)
	if retry.State != RetiredDeleteSucceeded {
		t.Fatalf("retry job = %#v", retry)
	}
	assertPathMissing(t, statePath)
}

func deletionStepFromJob(job RetiredDeletionJob, name string) StepResult {
	for _, step := range job.Steps {
		if step.Name == name {
			return step
		}
	}
	return StepResult{}
}

func TestRetiredDeleteRejectsActiveConflicts(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, f *fixture)
		code   string
	}{
		{
			name: "service still exists",
			mutate: func(_ *testing.T, f *fixture) {
				f.control.status = control.Status{State: "running", Available: true}
			},
			code: "retired_delete_unavailable",
		},
		{
			name: "manifest reappears",
			mutate: func(t *testing.T, f *fixture) {
				writeManifest(t, f.servicesDir, "sample-app", f.project, true, "SuperWisdom.SampleApp")
			},
			code: "retired_delete_unavailable",
		},
		{
			name: "original directory reappears",
			mutate: func(t *testing.T, f *fixture) {
				if err := os.MkdirAll(f.project, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			code: "retired_delete_unavailable",
		},
		{
			name: "protected target",
			mutate: func(t *testing.T, f *fixture) {
				record, err := f.manager.loadOperation("sample-app")
				if err != nil {
					t.Fatal(err)
				}
				record.Target = currentServiceTarget("SuperWisdom.Nginx")
				if err := f.manager.saveOperation(record); err != nil {
					t.Fatal(err)
				}
			},
			code: "protected",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			item := completedRetirement(t, f)
			test.mutate(t, f)
			_, err := f.manager.StartRetiredDelete(
				context.Background(),
				item.Key,
				deleteRequestFor(item),
				"admin",
				"192.0.2.50",
			)
			if err == nil {
				t.Fatal("StartRetiredDelete() error = nil")
			}
			operation := operationError(t, err)
			if operation.Code != test.code {
				t.Fatalf("code = %q, want %q: %v", operation.Code, test.code, err)
			}
			assertPathPresent(t, item.QuarantinePath)
			assertPathPresent(t, item.ArchivePath)
		})
	}
}

func TestRetiredDeleteRejectsUnsafePaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path safety")
	}
	tests := []struct {
		name   string
		mutate func(*operationRecord)
	}{
		{
			name: "UNC quarantine",
			mutate: func(record *operationRecord) {
				record.QuarantinePath = `\\server\share\sample-app-20261120T000000Z`
			},
		},
		{
			name: "volume root quarantine",
			mutate: func(record *operationRecord) {
				record.QuarantinePath = `C:\`
			},
		},
		{
			name: "cross volume quarantine",
			mutate: func(record *operationRecord) {
				record.QuarantinePath = `Z:\_superwisdom-retired\sample-app-20261120T000000Z`
			},
		},
		{
			name: "archive outside retired directory",
			mutate: func(record *operationRecord) {
				record.ArchivePath = filepath.Join(filepath.Dir(record.ArchivePath), "..", "archive.json")
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			item := completedRetirement(t, f)
			record, err := f.manager.loadOperation(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			test.mutate(record)
			if err := f.manager.saveOperation(record); err != nil {
				t.Fatal(err)
			}
			record, err = f.manager.loadOperation(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			retired := retiredRecord{
				operation: record,
				statePath: f.manager.operationPath(record.ID),
				key:       item.Key,
			}
			_, err = f.manager.preflightRetiredDelete(
				context.Background(),
				retired,
				recordDeleteRequest(retired),
				nil,
				"retired-delete-test",
			)
			if err == nil {
				t.Fatal("preflight error = nil")
			}
			operation := operationError(t, err)
			if operation.Code != "unsafe_retired_path" {
				t.Fatalf("code = %q: %v", operation.Code, err)
			}
		})
	}
}

func TestRetiredDeleteRejectsReparsePoint(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	realPath := item.QuarantinePath + "-real"
	if err := os.Rename(item.QuarantinePath, realPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, item.QuarantinePath); err != nil {
		t.Skipf("cannot create directory symlink: %v", err)
	}
	record, err := f.manager.loadOperation(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	retired := retiredRecord{
		operation: record,
		statePath: f.manager.operationPath(record.ID),
		key:       item.Key,
	}
	_, err = f.manager.preflightRetiredDelete(
		context.Background(),
		retired,
		recordDeleteRequest(retired),
		nil,
		"retired-delete-test",
	)
	if err == nil {
		t.Fatal("preflight error = nil")
	}
	operation := operationError(t, err)
	if operation.Code != "unsafe_retired_path" {
		t.Fatalf("code = %q: %v", operation.Code, err)
	}
}

func TestRetiredDeleteConcurrentRequestIsRejected(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	f.manager.removeTree = func(path string) error {
		startOnce.Do(func() { close(started) })
		<-release
		return os.RemoveAll(path)
	}
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
	})

	first := startRetiredDelete(t, f, item)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first deletion did not reach directory removal")
	}
	_, err := f.manager.StartRetiredDelete(
		context.Background(),
		item.Key,
		deleteRequestFor(item),
		"admin",
		"192.0.2.50",
	)
	if err == nil {
		t.Fatal("concurrent StartRetiredDelete() error = nil")
	}
	operation := operationError(t, err)
	if operation.Code != "retired_delete_conflict" {
		t.Fatalf("conflict code = %q", operation.Code)
	}
	releaseOnce.Do(func() { close(release) })
	first = waitRetiredDelete(t, f, first.ID)
	if first.State != RetiredDeleteSucceeded {
		t.Fatalf("first job = %#v", first)
	}
}

func TestRecoverInterruptedRetiredDeleteRequiresManualRetry(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	record, err := f.manager.loadOperation(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	job := &retiredDeletionRecord{
		Version:            retiredDeletionRecordVersion,
		ID:                 newRetiredDeletionID(f.manager.now()),
		Key:                item.Key,
		ServiceID:          item.ID,
		ServiceName:        item.ServiceName,
		Target:             item.Target,
		State:              RetiredDeleteRunning,
		StartedAt:          f.manager.now(),
		StagedPath:         filepath.Join(f.root, "_superwisdom-retired", "_superwisdom-delete", item.Key+"-interrupted"),
		QuarantinePath:     item.QuarantinePath,
		ArchivePath:        item.ArchivePath,
		StatePath:          f.manager.operationPath(item.ID),
		OperationUpdatedAt: record.UpdatedAt,
		Steps: []StepResult{
			{Name: RetiredDeleteStepRecord, Status: StepSucceeded},
			{Name: RetiredDeleteStepPreflight, Status: StepSucceeded},
			{Name: RetiredDeleteStepStageDirectory, Status: StepRunning},
			{Name: RetiredDeleteStepRemoveDirectory, Status: StepPending},
			{Name: RetiredDeleteStepRemoveArchive, Status: StepPending},
			{Name: RetiredDeleteStepRemoveState, Status: StepPending},
		},
	}
	if err := f.manager.saveRetiredDeletion(job); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.recoverInterruptedRetiredDeletes(); err != nil {
		t.Fatal(err)
	}
	recovered, err := f.manager.RetiredDeletion(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.State != RetiredDeleteNeedsAttention || !recovered.CanRetry {
		t.Fatalf("recovered job = %#v", recovered)
	}
	if step := deletionStepFromJob(recovered, RetiredDeleteStepStageDirectory); step.Status != StepFailed {
		t.Fatalf("stage step = %#v", step)
	}

	retryItem, err := f.manager.RetiredInfo(context.Background(), item.Key)
	if err != nil {
		t.Fatal(err)
	}
	if !retryItem.CanDelete {
		t.Fatalf("retry item = %#v", retryItem)
	}
	recovered = waitRetiredDelete(t, f, startRetiredDelete(t, f, retryItem).ID)
	if recovered.State != RetiredDeleteSucceeded {
		t.Fatalf("retry job = %#v", recovered)
	}
}

func TestRetiredRetentionUsesCompletedAtWithLegacyFallback(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	if !item.ExpiresAt.Equal(item.CompletedAt.Add(retiredRetentionPeriod)) {
		t.Fatalf("expiresAt = %s, completedAt = %s", item.ExpiresAt, item.CompletedAt)
	}
	if item.RetentionState != RetentionStatePending {
		t.Fatalf("retentionState = %q", item.RetentionState)
	}

	record, err := f.manager.loadOperation(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacyCompletedAt := item.CompletedAt.Add(-48 * time.Hour)
	record.CompletedAt = nil
	record.UpdatedAt = legacyCompletedAt
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.manager.operationPath(item.ID), append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	legacy, err := f.manager.RetiredInfo(context.Background(), item.Key)
	if err != nil {
		t.Fatal(err)
	}
	if !legacy.CompletedAt.Equal(legacyCompletedAt) {
		t.Fatalf("legacy completedAt = %s, want %s", legacy.CompletedAt, legacyCompletedAt)
	}
	if !legacy.ExpiresAt.Equal(legacyCompletedAt.Add(retiredRetentionPeriod)) {
		t.Fatalf("legacy expiresAt = %s", legacy.ExpiresAt)
	}
}

func TestRetentionSweepWaitsForSevenDayBoundary(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	beforeExpiry := item.ExpiresAt.Add(-time.Second)
	f.manager.now = func() time.Time { return beforeExpiry }

	if err := f.manager.RunRetentionSweep(context.Background()); err != nil {
		t.Fatalf("RunRetentionSweep() early error = %v", err)
	}
	assertPathPresent(t, item.QuarantinePath)
	assertPathPresent(t, item.ArchivePath)
	jobs, err := f.manager.loadRetiredDeletions()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("early deletion jobs = %#v", jobs)
	}

	f.manager.now = func() time.Time { return item.ExpiresAt }
	if err := f.manager.RunRetentionSweep(context.Background()); err != nil {
		t.Fatalf("RunRetentionSweep() due error = %v", err)
	}
	assertPathMissing(t, item.QuarantinePath)
	assertPathMissing(t, item.ArchivePath)
	assertPathMissing(t, f.manager.operationPath(item.ID))

	jobs, err = f.manager.loadRetiredDeletions()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("deletion jobs = %#v", jobs)
	}
	job := jobs[0].view()
	if job.State != RetiredDeleteSucceeded || job.Trigger != RetiredDeleteTriggerRetention {
		t.Fatalf("job = %#v", job)
	}
	if jobs[0].Actor != "system:retention" {
		t.Fatalf("actor = %q", jobs[0].Actor)
	}
	auditText := waitForAudit(t, f.auditPath)
	if !strings.Contains(auditText, `"actor":"system:retention"`) ||
		!strings.Contains(auditText, `"trigger":"retention"`) {
		t.Fatalf("retention audit = %s", auditText)
	}
}

func TestRetentionSweepBlocksUnsafeRecords(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, f *fixture)
		reason string
	}{
		{
			name: "original directory reappears",
			mutate: func(t *testing.T, f *fixture) {
				if err := os.MkdirAll(f.project, 0o700); err != nil {
					t.Fatal(err)
				}
			},
			reason: "原项目目录重新出现",
		},
		{
			name: "manifest reappears",
			mutate: func(t *testing.T, f *fixture) {
				writeManifest(t, f.servicesDir, "sample-app", f.project, true, "SuperWisdom.SampleApp")
			},
			reason: "服务清单重新出现",
		},
		{
			name: "service reappears",
			mutate: func(_ *testing.T, f *fixture) {
				f.control.status = control.Status{State: "stopped", Available: true}
			},
			reason: "同名 Windows 服务仍然存在",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			item := completedRetirement(t, f)
			test.mutate(t, f)
			f.manager.now = func() time.Time { return item.ExpiresAt.Add(time.Minute) }

			if err := f.manager.RunRetentionSweep(context.Background()); err != nil {
				t.Fatalf("RunRetentionSweep() error = %v", err)
			}
			assertPathPresent(t, item.QuarantinePath)
			assertPathPresent(t, item.ArchivePath)
			blocked, err := f.manager.RetiredInfo(context.Background(), item.Key)
			if err != nil {
				t.Fatal(err)
			}
			if blocked.RetentionState != RetentionStateBlocked ||
				!strings.Contains(blocked.Reason, test.reason) {
				t.Fatalf("blocked item = %#v", blocked)
			}
			auditText := waitForAudit(t, f.auditPath)
			if !strings.Contains(auditText, `"result":"blocked"`) {
				t.Fatalf("blocked audit = %s", auditText)
			}
		})
	}
}

func TestRetentionWorkerScansImmediately(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	f.manager.now = func() time.Time { return item.ExpiresAt }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.manager.StartRetentionWorker(ctx, time.Hour)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(f.manager.operationPath(item.ID)); errors.Is(err, os.ErrNotExist) {
			items, retiredErr := f.manager.Retired(context.Background())
			if retiredErr != nil {
				t.Fatal(retiredErr)
			}
			if len(items) != 0 {
				t.Fatalf("retired items after immediate sweep = %#v", items)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("retention worker did not process the due record immediately")
}

func TestRetentionSweepRespectsActiveManualDeletion(t *testing.T) {
	f := newFixture(t)
	item := completedRetirement(t, f)
	f.manager.now = func() time.Time { return item.ExpiresAt.Add(time.Minute) }

	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	f.manager.removeTree = func(path string) error {
		startOnce.Do(func() { close(started) })
		<-release
		return os.RemoveAll(path)
	}
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
	})

	manual := startRetiredDelete(t, f, item)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("manual deletion did not reach directory removal")
	}
	if err := f.manager.RunRetentionSweep(context.Background()); err != nil {
		t.Fatalf("RunRetentionSweep() conflict error = %v", err)
	}
	releaseOnce.Do(func() { close(release) })
	manual = waitRetiredDelete(t, f, manual.ID)
	if manual.State != RetiredDeleteSucceeded || manual.Trigger != RetiredDeleteTriggerManual {
		t.Fatalf("manual job = %#v", manual)
	}
	jobs, err := f.manager.loadRetiredDeletions()
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Trigger == RetiredDeleteTriggerRetention {
			t.Fatalf("retention job ran concurrently: %#v", job.view())
		}
	}
}
