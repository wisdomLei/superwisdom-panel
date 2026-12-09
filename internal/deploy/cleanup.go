package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	CleanupKindNormal   = "normal"
	CleanupKindRollback = "rollback"

	CleanupDefaultBackupKeep = 2
	CleanupMaxBackupKeep     = 10

	CleanupOperationJobs    = "failed-jobs"
	CleanupOperationLogs    = "logs"
	CleanupOperationBackups = "backups"
)

type CleanupJob struct {
	ID           string     `json:"id"`
	Version      string     `json:"version"`
	Status       string     `json:"status"`
	UploadedAt   time.Time  `json:"uploadedAt"`
	CompletedAt  *time.Time `json:"completedAt,omitempty"`
	PackageBytes int64      `json:"packageBytes"`
}

type CleanupBackup struct {
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Bytes      int64     `json:"bytes"`
	ModifiedAt time.Time `json:"modifiedAt"`
	Eligible   bool      `json:"eligible"`
	Reason     string    `json:"reason,omitempty"`
}

type CleanupPlan struct {
	ServiceID         string          `json:"serviceId"`
	InstallRoot       string          `json:"installRoot,omitempty"`
	BackupsApplicable bool            `json:"backupsApplicable"`
	BackupsReason     string          `json:"backupsReason,omitempty"`
	BackupKeep        int             `json:"backupKeep"`
	Active            bool            `json:"active"`
	InFlightJobIDs    []string        `json:"inFlightJobIds,omitempty"`
	FailedJobs        []CleanupJob    `json:"failedJobs"`
	Backups           []CleanupBackup `json:"backups"`
}

type JobCleanupResult struct {
	Requested       int      `json:"requested"`
	Deleted         int      `json:"deleted"`
	PackagesDeleted int      `json:"packagesDeleted"`
	BytesFreed      int64    `json:"bytesFreed"`
	PackageErrors   []string `json:"packageErrors,omitempty"`
}

type BackupCleanupResult struct {
	Requested  int      `json:"requested"`
	Deleted    int      `json:"deleted"`
	BytesFreed int64    `json:"bytesFreed"`
	Failed     []string `json:"failed,omitempty"`
}

// PlanCleanup describes what the cleanup endpoint may delete for one service.
// installRoot comes from the published manifest; it is only accepted when it
// matches the fixed deploy root for this service, so the caller cannot point
// cleanup at an arbitrary directory.
func (m *Manager) PlanCleanup(
	serviceID, installRoot string,
	backupKeep int,
	releaseJobRefs bool,
) (CleanupPlan, error) {
	m.expirePending()
	serviceID = strings.ToLower(strings.TrimSpace(serviceID))
	plan := CleanupPlan{
		ServiceID:   serviceID,
		InstallRoot: filepath.Clean(installRoot),
		BackupKeep:  normalizeBackupKeep(backupKeep),
		FailedJobs:  []CleanupJob{},
		Backups:     []CleanupBackup{},
	}
	if serviceID == "" {
		return plan, deployError("invalid_request", "服务 ID 不能为空", nil)
	}

	expectedRoot := filepath.Join(m.deployRoot, serviceID)
	if !strings.EqualFold(expectedRoot, filepath.Clean(installRoot)) {
		plan.BackupsApplicable = false
		plan.BackupsReason = "服务不在 SuperWisdom 部署目录中，无法清理备份"
	} else {
		plan.BackupsApplicable = true
	}

	m.mu.Lock()
	if m.activeID != "" {
		plan.Active = true
	}
	protectedBackups := make(map[string]struct{})
	for id, record := range m.jobs {
		if !strings.EqualFold(record.ServiceID, serviceID) {
			continue
		}
		switch record.Status {
		case StatusApproved, StatusRunning:
			plan.InFlightJobIDs = append(plan.InFlightJobIDs, id)
			protectBackup(protectedBackups, id, record.BackupPath)
		case StatusFailed, StatusNeedsAttention:
			if id == m.activeID {
				plan.Active = true
				break
			}
			// When the caller clears failed records in the same request, the
			// records (and the backups only they reference) are about to go
			// away, so their backups become eligible.
			if !releaseJobRefs {
				protectBackup(protectedBackups, id, record.BackupPath)
			}
			plan.FailedJobs = append(plan.FailedJobs, CleanupJob{
				ID:           record.ID,
				Version:      record.Version,
				Status:       record.Status,
				UploadedAt:   record.UploadedAt,
				CompletedAt:  record.CompletedAt,
				PackageBytes: record.PackageBytes,
			})
		}
	}
	m.mu.Unlock()
	sort.Slice(plan.FailedJobs, func(i, j int) bool {
		if plan.FailedJobs[i].UploadedAt.Equal(plan.FailedJobs[j].UploadedAt) {
			return plan.FailedJobs[i].ID > plan.FailedJobs[j].ID
		}
		return plan.FailedJobs[i].UploadedAt.After(plan.FailedJobs[j].UploadedAt)
	})
	sort.Strings(plan.InFlightJobIDs)

	if !plan.BackupsApplicable {
		return plan, nil
	}
	backups, reason := m.planBackups(expectedRoot, plan.BackupKeep, protectedBackups)
	if reason != "" {
		plan.BackupsApplicable = false
		plan.BackupsReason = reason
		return plan, nil
	}
	plan.Backups = backups
	return plan, nil
}

func (m *Manager) planBackups(
	installRoot string,
	backupKeep int,
	protected map[string]struct{},
) ([]CleanupBackup, string) {
	root := filepath.Join(installRoot, "backups")
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return []CleanupBackup{}, ""
	}
	if err != nil {
		return nil, fmt.Sprintf("无法读取备份目录：%v", err)
	}
	if !info.IsDir() {
		return nil, "备份路径不是目录"
	}
	reparse, err := pathHasReparsePoint(root)
	if err != nil {
		return nil, fmt.Sprintf("无法检查备份目录：%v", err)
	}
	if reparse {
		return nil, "备份目录包含重解析点"
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Sprintf("无法读取备份目录：%v", err)
	}

	var backups []CleanupBackup
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() ||
			strings.EqualFold(name, releaseRetainedDirectory) ||
			strings.HasPrefix(name, ".") ||
			strings.HasPrefix(strings.ToLower(name), strings.ToLower(failedReleaseDirectory)) {
			continue
		}
		full := filepath.Join(root, name)
		item := CleanupBackup{Name: name, Kind: CleanupKindNormal}
		if strings.HasSuffix(strings.ToLower(name), "-rollback-current") {
			item.Kind = CleanupKindRollback
		}
		entryInfo, err := entry.Info()
		if err != nil {
			item.Reason = "unreadable"
		} else {
			item.ModifiedAt = entryInfo.ModTime()
		}
		if entryIsReparsePoint(full) {
			item.Reason = "reparse"
		} else if size, err := directorySize(full); err != nil {
			item.Reason = "unreadable"
		} else {
			item.Bytes = size
		}
		if item.Reason == "" {
			if _, ok := protected[strings.ToLower(name)]; ok {
				item.Reason = "referenced"
			}
		}
		item.Eligible = item.Reason == ""
		backups = append(backups, item)
	}

	// Keep the newest backups; rollback snapshots are never counted as a kept
	// version because they are transient copies created by a failed rollback.
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].Kind != backups[j].Kind {
			return backups[i].Kind == CleanupKindRollback
		}
		if backups[i].ModifiedAt.Equal(backups[j].ModifiedAt) {
			return backups[i].Name > backups[j].Name
		}
		return backups[i].ModifiedAt.After(backups[j].ModifiedAt)
	})
	kept := 0
	for index := range backups {
		if backups[index].Kind != CleanupKindNormal || !backups[index].Eligible {
			continue
		}
		if kept < backupKeep {
			backups[index].Eligible = false
			backups[index].Reason = "keep"
			kept++
		}
	}
	return backups, ""
}

// CleanupFailedJobs removes failed and needs-attention records for one service.
// Package files are deleted only when they still live in the deployment inbox
// and no remaining job references them.
func (m *Manager) CleanupFailedJobs(serviceID string) (JobCleanupResult, error) {
	m.cleanupMu.Lock()
	defer m.cleanupMu.Unlock()
	serviceID = strings.ToLower(strings.TrimSpace(serviceID))
	result := JobCleanupResult{}
	m.mu.Lock()
	if m.activeID != "" {
		m.mu.Unlock()
		return result, deployError("deployment_busy", "已有部署任务正在执行", nil)
	}
	removed := make(map[string]*jobRecord)
	for id, record := range m.jobs {
		if !strings.EqualFold(record.ServiceID, serviceID) {
			continue
		}
		if record.Status != StatusFailed && record.Status != StatusNeedsAttention {
			continue
		}
		removed[id] = record
		delete(m.jobs, id)
	}
	if len(removed) == 0 {
		m.mu.Unlock()
		return result, nil
	}
	if err := saveJobs(m.jobsPath, m.jobs); err != nil {
		for id, record := range removed {
			m.jobs[id] = record
		}
		m.mu.Unlock()
		return result, deployError("state_write_failed", "保存部署状态失败", err)
	}
	referenced := make(map[string]struct{})
	for _, record := range m.jobs {
		if record.PackagePath != "" {
			referenced[strings.ToLower(filepath.Clean(record.PackagePath))] = struct{}{}
		}
	}
	m.mu.Unlock()

	result.Requested = len(removed)
	result.Deleted = len(removed)
	for _, record := range removed {
		path := strings.TrimSpace(record.PackagePath)
		if path == "" {
			continue
		}
		clean := filepath.Clean(path)
		if !pathWithin(clean, m.inboxDir) {
			continue
		}
		if _, ok := referenced[strings.ToLower(clean)]; ok {
			continue
		}
		if entryIsReparsePoint(clean) {
			result.PackageErrors = append(result.PackageErrors, clean+": 拒绝删除重解析点")
			continue
		}
		info, err := os.Lstat(clean)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			result.PackageErrors = append(result.PackageErrors, fmt.Sprintf("%s: %v", clean, err))
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(clean); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			result.PackageErrors = append(result.PackageErrors, fmt.Sprintf("%s: %v", clean, err))
			continue
		}
		result.PackagesDeleted++
		result.BytesFreed += info.Size()
	}
	m.notifyChange()
	return result, nil
}

// CleanupBackups permanently removes backup directories that PlanCleanup marks
// eligible. The plan is recomputed here so a stale UI can never delete a
// directory that became referenced after it was rendered.
func (m *Manager) CleanupBackups(
	serviceID, installRoot string,
	backupKeep int,
) (BackupCleanupResult, error) {
	m.cleanupMu.Lock()
	defer m.cleanupMu.Unlock()
	// Failed-job references are not released here. If CleanupFailedJobs already
	// removed those records, filtering them out is enough; if it failed, the
	// remaining records keep protecting their backups.
	plan, err := m.PlanCleanup(serviceID, installRoot, backupKeep, false)
	if err != nil {
		return BackupCleanupResult{}, err
	}
	result := BackupCleanupResult{}
	if !plan.BackupsApplicable {
		return result, deployError("unsafe_cleanup_path", firstNonEmpty(plan.BackupsReason, "无法清理该服务的备份"), nil)
	}
	root := filepath.Join(filepath.Clean(installRoot), "backups")
	for _, item := range plan.Backups {
		if !item.Eligible {
			continue
		}
		result.Requested++
		full := filepath.Join(root, item.Name)
		if !pathWithin(full, root) {
			result.Failed = append(result.Failed, item.Name+": 路径越界")
			continue
		}
		if entryIsReparsePoint(full) {
			result.Failed = append(result.Failed, item.Name+": 重解析点")
			continue
		}
		if err := rejectReparseTree(full); err != nil {
			result.Failed = append(result.Failed, fmt.Sprintf("%s: %v", item.Name, err))
			continue
		}
		if err := os.RemoveAll(full); err != nil {
			result.Failed = append(result.Failed, fmt.Sprintf("%s: %v", item.Name, err))
			continue
		}
		result.Deleted++
		result.BytesFreed += item.Bytes
	}
	m.notifyChange()
	return result, nil
}

func protectBackup(set map[string]struct{}, jobID, backupPath string) {
	if strings.TrimSpace(backupPath) == "" {
		return
	}
	set[strings.ToLower(filepath.Base(backupPath))] = struct{}{}
	set[strings.ToLower(jobID+"-rollback-current")] = struct{}{}
}

func normalizeBackupKeep(value int) int {
	if value <= 0 {
		return CleanupDefaultBackupKeep
	}
	if value > CleanupMaxBackupKeep {
		return CleanupMaxBackupKeep
	}
	return value
}

func rejectReparseTree(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entryIsReparsePoint(path) {
			return fmt.Errorf("目录包含重解析点：%s", filepath.Base(path))
		}
		return nil
	})
}
