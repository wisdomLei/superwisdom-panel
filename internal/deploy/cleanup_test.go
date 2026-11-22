package deploy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func cleanupRecord(id, serviceID, status string) *jobRecord {
	return &jobRecord{
		Job: Job{
			ID:         id,
			ServiceID:  serviceID,
			Version:    "1.0.0",
			Status:     status,
			UploadedAt: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC),
		},
	}
}

func TestCleanupFailedJobsDeletesOnlyFailedRecords(t *testing.T) {
	fixture := newDeploymentFixture(t)
	inboxPackage := filepath.Join(fixture.manager.inboxDir, "failed.zip")
	if err := os.WriteFile(inboxPackage, []byte("package"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsidePackage := filepath.Join(t.TempDir(), "outside.zip")
	if err := os.WriteFile(outsidePackage, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}

	failed := cleanupRecord("failed-1", "sample-app", StatusFailed)
	failed.PackagePath = inboxPackage
	needsAttention := cleanupRecord("attention-1", "sample-app", StatusNeedsAttention)
	needsAttention.PackagePath = outsidePackage
	succeeded := cleanupRecord("ok-1", "sample-app", StatusSucceeded)
	uploaded := cleanupRecord("uploaded-1", "sample-app", StatusUploaded)
	rejected := cleanupRecord("rejected-1", "sample-app", StatusRejected)
	other := cleanupRecord("other-1", "other-app", StatusFailed)

	fixture.manager.jobs = map[string]*jobRecord{
		failed.ID:         failed,
		needsAttention.ID: needsAttention,
		succeeded.ID:      succeeded,
		uploaded.ID:       uploaded,
		rejected.ID:       rejected,
		other.ID:          other,
	}
	result, err := fixture.manager.CleanupFailedJobs("sample-app")
	if err != nil {
		t.Fatalf("CleanupFailedJobs() error = %v", err)
	}
	if result.Deleted != 2 || result.PackagesDeleted != 1 {
		t.Fatalf("result = %#v", result)
	}
	for _, id := range []string{"failed-1", "attention-1"} {
		if _, ok := fixture.manager.jobs[id]; ok {
			t.Fatalf("job %s was not deleted", id)
		}
	}
	for _, id := range []string{"ok-1", "uploaded-1", "rejected-1", "other-1"} {
		if _, ok := fixture.manager.jobs[id]; !ok {
			t.Fatalf("job %s was deleted", id)
		}
	}
	if _, err := os.Stat(inboxPackage); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("inbox package still exists: %v", err)
	}
	if _, err := os.Stat(outsidePackage); err != nil {
		t.Fatalf("package outside the inbox was touched: %v", err)
	}
	saved, err := loadJobs(fixture.manager.jobsPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := saved["failed-1"]; ok {
		t.Fatal("deleted job was persisted back to jobs.json")
	}
}

func TestCleanupFailedJobsRejectsActiveDeployment(t *testing.T) {
	fixture := newDeploymentFixture(t)
	fixture.manager.jobs = map[string]*jobRecord{
		"failed-1": cleanupRecord("failed-1", "sample-app", StatusFailed),
	}
	fixture.manager.activeID = "failed-1"
	if _, err := fixture.manager.CleanupFailedJobs("sample-app"); deploymentCode(err) != "deployment_busy" {
		t.Fatalf("error = %v, want deployment_busy", err)
	}
	if _, ok := fixture.manager.jobs["failed-1"]; !ok {
		t.Fatal("active job was deleted")
	}
}

func makeBackup(t *testing.T, root, name string, mod time.Time) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "data.bin"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPlanCleanupKeepsNewestAndOffersRollbackSnapshots(t *testing.T) {
	fixture := newDeploymentFixture(t)
	installRoot := filepath.Join(fixture.manager.deployRoot, "sample-app")
	backupsRoot := filepath.Join(installRoot, "backups")
	base := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	oldest := makeBackup(t, backupsRoot, "20261120T070000Z-dep-a", base)
	makeBackup(t, backupsRoot, "20261120T080000Z-dep-b", base.Add(time.Hour))
	makeBackup(t, backupsRoot, "20261120T090000Z-dep-c", base.Add(2*time.Hour))
	rollback := makeBackup(t, backupsRoot, "dep-old-rollback-current", base)
	retained := makeBackup(t, backupsRoot, releaseRetainedDirectory, base)
	fixture.manager.jobs = map[string]*jobRecord{}

	plan, err := fixture.manager.PlanCleanup("sample-app", installRoot, 2, true)
	if err != nil {
		t.Fatalf("PlanCleanup() error = %v", err)
	}
	if !plan.BackupsApplicable {
		t.Fatalf("backups not applicable: %s", plan.BackupsReason)
	}
	eligible := map[string]bool{}
	for _, entry := range plan.Backups {
		eligible[entry.Name] = entry.Eligible
	}
	if !eligible[filepath.Base(oldest)] {
		t.Fatal("oldest normal backup should be eligible")
	}
	if !eligible[filepath.Base(rollback)] {
		t.Fatal("rollback snapshot should be eligible")
	}
	if eligible["20261120T080000Z-dep-b"] || eligible["20261120T090000Z-dep-c"] {
		t.Fatal("kept backups were marked eligible")
	}
	if _, ok := eligible[releaseRetainedDirectory]; ok {
		t.Fatal("_retained must not be part of the plan")
	}

	result, err := fixture.manager.CleanupBackups("sample-app", installRoot, 2)
	if err != nil {
		t.Fatalf("CleanupBackups() error = %v", err)
	}
	if result.Deleted != 2 {
		t.Fatalf("result = %#v", result)
	}
	if _, err := os.Stat(oldest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("old backup still exists")
	}
	if _, err := os.Stat(rollback); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("rollback snapshot still exists")
	}
	if _, err := os.Stat(retained); err != nil {
		t.Fatal("_retained was touched")
	}
}

func TestPlanCleanupProtectsReferencedBackups(t *testing.T) {
	fixture := newDeploymentFixture(t)
	installRoot := filepath.Join(fixture.manager.deployRoot, "sample-app")
	backupsRoot := filepath.Join(installRoot, "backups")
	base := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	protected := makeBackup(t, backupsRoot, "20261120T070000Z-dep-failed", base)
	makeBackup(t, backupsRoot, "20261120T090000Z-dep-newest", base.Add(2*time.Hour))

	record := cleanupRecord("dep-failed", "sample-app", StatusNeedsAttention)
	record.BackupPath = protected
	fixture.manager.jobs = map[string]*jobRecord{record.ID: record}

	plan, err := fixture.manager.PlanCleanup("sample-app", installRoot, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range plan.Backups {
		if entry.Name == filepath.Base(protected) {
			if entry.Eligible || entry.Reason != "referenced" {
				t.Fatalf("protected backup = %#v", entry)
			}
		}
	}
	plan, err = fixture.manager.PlanCleanup("sample-app", installRoot, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range plan.Backups {
		if entry.Name == filepath.Base(protected) && !entry.Eligible {
			t.Fatalf("released backup = %#v", entry)
		}
	}
}

func TestPlanCleanupRejectsForeignInstallRoot(t *testing.T) {
	fixture := newDeploymentFixture(t)
	plan, err := fixture.manager.PlanCleanup("sample-app", filepath.Join(t.TempDir(), "elsewhere"), 2, false)
	if err != nil {
		t.Fatalf("PlanCleanup() error = %v", err)
	}
	if plan.BackupsApplicable {
		t.Fatal("foreign install root was accepted")
	}
	if _, err := fixture.manager.CleanupBackups("sample-app", filepath.Join(t.TempDir(), "elsewhere"), 2); deploymentCode(err) != "unsafe_cleanup_path" {
		t.Fatalf("CleanupBackups() error = %v", err)
	}
}
