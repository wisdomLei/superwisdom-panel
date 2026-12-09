package management

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/registry"
)

const (
	retiredDeletionRecordVersion = 1
	retiredDeletionSuccessTTL    = 30 * 24 * time.Hour
	retiredRetentionPeriod       = 7 * 24 * time.Hour
)

type retiredRecord struct {
	operation *operationRecord
	statePath string
	key       string
}

type retiredDeletionRecord struct {
	Version            int          `json:"version"`
	ID                 string       `json:"id"`
	Key                string       `json:"key"`
	ServiceID          string       `json:"serviceId"`
	ServiceName        string       `json:"serviceName"`
	Target             string       `json:"target"`
	State              string       `json:"state"`
	Trigger            string       `json:"trigger,omitempty"`
	StartedAt          time.Time    `json:"startedAt"`
	UpdatedAt          time.Time    `json:"updatedAt"`
	CompletedAt        *time.Time   `json:"completedAt,omitempty"`
	Error              string       `json:"error,omitempty"`
	Steps              []StepResult `json:"steps"`
	StagedPath         string       `json:"stagedPath,omitempty"`
	QuarantinePath     string       `json:"quarantinePath"`
	ArchivePath        string       `json:"archivePath"`
	StatePath          string       `json:"statePath"`
	OperationUpdatedAt time.Time    `json:"operationUpdatedAt"`
	Actor              string       `json:"actor,omitempty"`
	RemoteIP           string       `json:"remoteIp,omitempty"`
}

type retiredDeletePlan struct {
	stagePath        string
	quarantineExists bool
	stageExists      bool
	directoryRemoved bool
	archiveRemoved   bool
}

func (r *retiredDeletionRecord) view() *RetiredDeletionJob {
	if r == nil {
		return nil
	}
	canRetry := r.State == RetiredDeleteFailed || r.State == RetiredDeleteNeedsAttention
	return &RetiredDeletionJob{
		ID:             r.ID,
		Key:            r.Key,
		ServiceID:      r.ServiceID,
		ServiceName:    r.ServiceName,
		Target:         r.Target,
		State:          r.State,
		Trigger:        effectiveRetiredTrigger(r.Trigger),
		StartedAt:      r.StartedAt,
		UpdatedAt:      r.UpdatedAt,
		CompletedAt:    timePointerValue(r.CompletedAt),
		Error:          r.Error,
		CanRetry:       canRetry,
		CanResume:      canRetry,
		Steps:          append([]StepResult(nil), r.Steps...),
		StagedPath:     r.StagedPath,
		QuarantinePath: r.QuarantinePath,
		ArchivePath:    r.ArchivePath,
	}
}

func effectiveRetiredTrigger(trigger string) string {
	if trigger == RetiredDeleteTriggerRetention {
		return RetiredDeleteTriggerRetention
	}
	return RetiredDeleteTriggerManual
}

func timePointerValue(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func (m *Manager) Retired(ctx context.Context) ([]RetiredService, error) {
	records, err := m.completedRetiredRecords()
	if err != nil {
		return nil, err
	}
	jobs, err := m.loadRetiredDeletions()
	if err != nil {
		return nil, err
	}
	latest := latestRetiredDeletions(jobs)
	result := make([]RetiredService, 0, len(records))
	for _, record := range records {
		item := m.retiredService(ctx, record, latest[strings.ToLower(record.key)])
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].CompletedAt.Equal(result[j].CompletedAt) {
			return strings.ToLower(result[i].Key) < strings.ToLower(result[j].Key)
		}
		return result[i].CompletedAt.After(result[j].CompletedAt)
	})
	return result, nil
}

func (m *Manager) RetiredInfo(ctx context.Context, key string) (RetiredService, error) {
	record, err := m.loadCompletedRetired(key)
	if err != nil {
		return RetiredService{}, err
	}
	jobs, err := m.loadRetiredDeletions()
	if err != nil {
		return RetiredService{}, err
	}
	latest := latestRetiredDeletions(jobs)
	return m.retiredService(ctx, record, latest[strings.ToLower(record.key)]), nil
}

func (m *Manager) retiredService(
	ctx context.Context,
	record retiredRecord,
	deletion *retiredDeletionRecord,
) RetiredService {
	completedAt := record.operation.completedTime()
	expiresAt := completedAt.Add(retiredRetentionPeriod)
	item := RetiredService{
		Key:                record.key,
		ID:                 record.operation.ID,
		ServiceName:        record.operation.ServiceName,
		Target:             record.operation.Target,
		QuarantinePath:     record.operation.QuarantinePath,
		ArchivePath:        record.operation.ArchivePath,
		CompletedAt:        completedAt,
		OperationUpdatedAt: record.operation.UpdatedAt,
		ExpiresAt:          expiresAt,
		RetentionState:     RetentionStatePending,
		Deletion:           deletion.view(),
	}

	sizePath := record.operation.QuarantinePath
	if deletion != nil && deletion.StagedPath != "" {
		if staged, err := pathIsDirectory(deletion.StagedPath); err == nil && staged {
			sizePath = deletion.StagedPath
		}
	}
	if sizePath != "" {
		item.Size = m.directorySize(ctx, m.inspectDirectory(sizePath))
	} else {
		item.Size = SizeInfo{Status: "unavailable"}
	}

	plan, err := m.preflightRetiredDelete(ctx, record, recordDeleteRequest(record), deletion, "inspection")
	deletionActive := deletion != nil &&
		(deletion.State == RetiredDeleteQueued || deletion.State == RetiredDeleteRunning)
	deletionBlocked := deletion != nil &&
		(deletion.State == RetiredDeleteFailed || deletion.State == RetiredDeleteNeedsAttention)
	switch {
	case deletionActive:
		item.RetentionState = RetentionStateDeleting
		item.Reason = "永久删除正在进行"
	case err == nil:
		item.CanDelete = true
		switch {
		case deletionBlocked:
			item.RetentionState = RetentionStateBlocked
			item.Reason = "上次永久删除未完成；到期回收会继续复核并重试"
		case m.now().UTC().Before(expiresAt):
			item.RetentionState = RetentionStatePending
		default:
			item.RetentionState = RetentionStateDue
		}
		if plan.directoryRemoved {
			item.Reason = "隔离目录已删除，可继续清理归档和状态"
		} else if plan.stageExists {
			item.Reason = "存在未完成的暂存删除任务，可继续"
		}
	default:
		item.RetentionState = RetentionStateBlocked
		item.Reason = deletionMessage(err)
	}
	return item
}

func recordDeleteRequest(record retiredRecord) RetiredDeleteRequest {
	return RetiredDeleteRequest{
		ConfirmID:          record.operation.ID,
		QuarantinePath:     record.operation.QuarantinePath,
		ArchivePath:        record.operation.ArchivePath,
		OperationUpdatedAt: record.operation.UpdatedAt,
	}
}

func deletionMessage(err error) string {
	var operationErr *Error
	if errors.As(err, &operationErr) {
		return operationErr.Message
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func (m *Manager) StartRetiredDelete(
	ctx context.Context,
	key string,
	request RetiredDeleteRequest,
	actor string,
	remoteIP string,
) (RetiredDeletionJob, error) {
	return m.startRetiredDelete(
		ctx,
		key,
		request,
		actor,
		remoteIP,
		RetiredDeleteTriggerManual,
	)
}

func (m *Manager) startRetiredDelete(
	ctx context.Context,
	key string,
	request RetiredDeleteRequest,
	actor string,
	remoteIP string,
	trigger string,
) (RetiredDeletionJob, error) {
	if trigger != RetiredDeleteTriggerRetention {
		trigger = RetiredDeleteTriggerManual
	}
	m.retiredDeleteMu.Lock()
	defer m.retiredDeleteMu.Unlock()

	if m.activeRetiredDelete != "" {
		return RetiredDeletionJob{}, newError(
			"retired_delete_conflict",
			"已有永久删除任务正在运行，请等待其完成",
			nil,
		)
	}
	record, err := m.loadCompletedRetired(key)
	if err != nil {
		return RetiredDeletionJob{}, err
	}
	jobs, err := m.loadRetiredDeletions()
	if err != nil {
		return RetiredDeletionJob{}, err
	}
	for _, job := range jobs {
		if job.State == RetiredDeleteQueued || job.State == RetiredDeleteRunning {
			return RetiredDeletionJob{}, newError(
				"retired_delete_conflict",
				"已有永久删除任务未结束，请刷新后重试",
				nil,
			)
		}
	}
	latest := latestRetiredDeletions(jobs)[strings.ToLower(record.key)]
	now := m.now().UTC()
	jobID := newRetiredDeletionID(now)
	plan, err := m.preflightRetiredDelete(ctx, record, request, latest, jobID)
	if err != nil {
		return RetiredDeletionJob{}, err
	}

	job := &retiredDeletionRecord{
		Version:            retiredDeletionRecordVersion,
		ID:                 jobID,
		Key:                record.key,
		ServiceID:          record.operation.ID,
		ServiceName:        record.operation.ServiceName,
		Target:             record.operation.Target,
		State:              RetiredDeleteQueued,
		Trigger:            trigger,
		StartedAt:          now,
		UpdatedAt:          now,
		StagedPath:         plan.stagePath,
		QuarantinePath:     record.operation.QuarantinePath,
		ArchivePath:        record.operation.ArchivePath,
		StatePath:          record.statePath,
		OperationUpdatedAt: record.operation.UpdatedAt,
		Actor:              actor,
		RemoteIP:           remoteIP,
	}
	for _, name := range []string{
		RetiredDeleteStepRecord,
		RetiredDeleteStepPreflight,
		RetiredDeleteStepStageDirectory,
		RetiredDeleteStepRemoveDirectory,
		RetiredDeleteStepRemoveArchive,
		RetiredDeleteStepRemoveState,
	} {
		job.Steps = append(job.Steps, StepResult{Name: name, Status: StepPending})
	}
	if err := m.saveRetiredDeletion(job); err != nil {
		return RetiredDeletionJob{}, newError(
			"retired_delete_state_failed",
			"无法保存永久删除任务，未执行任何删除",
			err,
		)
	}
	if err := m.writeRetiredDeleteAudit(job, "attempted", "开始永久删除隔离文件"); err != nil {
		job.State = RetiredDeleteFailed
		job.Error = "审计日志不可写，已拒绝永久删除"
		job.setStep(RetiredDeleteStepRecord, StepFailed, job.Error, now)
		_ = m.saveRetiredDeletion(job)
		return RetiredDeletionJob{}, retiredDeleteError(
			job,
			"audit_failed",
			job.Error,
			err,
		)
	}
	job.setStep(RetiredDeleteStepRecord, StepSucceeded, "永久删除任务已持久化", now)
	if err := m.saveRetiredDeletion(job); err != nil {
		return RetiredDeletionJob{}, retiredDeleteError(
			job,
			"retired_delete_state_failed",
			"永久删除任务已创建，但无法更新步骤状态；请刷新任务状态",
			err,
		)
	}

	m.activeRetiredDelete = job.ID
	snapshot := *job
	snapshot.Steps = append([]StepResult(nil), job.Steps...)
	go m.runRetiredDelete(context.Background(), job, &plan, actor, remoteIP)
	return *snapshot.view(), nil
}

func (m *Manager) RetiredDeletion(_ context.Context, jobID string) (RetiredDeletionJob, error) {
	job, err := m.loadRetiredDeletion(jobID)
	if err != nil {
		return RetiredDeletionJob{}, err
	}
	// A persisted terminal state means the worker has no more work to do, even
	// if it has not reached its deferred cleanup yet. Clearing the active marker
	// here lets a retry start as soon as the terminal result is visible.
	switch job.State {
	case RetiredDeleteSucceeded, RetiredDeleteFailed, RetiredDeleteNeedsAttention:
		m.retiredDeleteMu.Lock()
		if m.activeRetiredDelete == job.ID {
			m.activeRetiredDelete = ""
		}
		m.retiredDeleteMu.Unlock()
	}
	return *job.view(), nil
}

func (m *Manager) runRetiredDelete(
	ctx context.Context,
	job *retiredDeletionRecord,
	startPlan *retiredDeletePlan,
	actor string,
	remoteIP string,
) {
	defer func() {
		m.retiredDeleteMu.Lock()
		if m.activeRetiredDelete == job.ID {
			m.activeRetiredDelete = ""
		}
		m.retiredDeleteMu.Unlock()
	}()

	job.State = RetiredDeleteRunning
	job.Error = ""
	if err := m.saveRetiredDeletion(job); err != nil {
		return
	}

	record, err := m.loadCompletedRetired(job.Key)
	if err != nil {
		m.finishRetiredDeleteFailure(job, RetiredDeleteStepPreflight, err.Error(), RetiredDeleteNeedsAttention, err)
		return
	}
	latest, err := m.previousRetiredDeletion(job)
	if err != nil {
		m.finishRetiredDeleteFailure(job, RetiredDeleteStepPreflight, err.Error(), RetiredDeleteFailed, err)
		return
	}
	if latest != nil && strings.EqualFold(latest.ID, job.ID) {
		latest = nil
	}
	job.setStep(RetiredDeleteStepPreflight, StepRunning, "", m.now().UTC())
	_ = m.saveRetiredDeletion(job)
	plan, err := m.preflightRetiredDelete(ctx, record, recordDeleteRequest(record), latest, job.ID)
	if err != nil {
		m.finishRetiredDeleteFailure(job, RetiredDeleteStepPreflight, deletionMessage(err), RetiredDeleteNeedsAttention, err)
		return
	}
	if plan.stagePath != "" {
		job.StagedPath = plan.stagePath
	}
	job.setStep(RetiredDeleteStepPreflight, StepSucceeded, "路径、快照和服务状态校验通过", m.now().UTC())
	if err := m.saveRetiredDeletion(job); err != nil {
		return
	}

	if startPlan.directoryRemoved {
		plan.directoryRemoved = true
	}
	if !plan.directoryRemoved {
		if !plan.quarantineExists && !plan.stageExists {
			m.finishRetiredDeleteFailure(
				job,
				RetiredDeleteStepStageDirectory,
				"隔离目录和暂存目录都不存在，无法安全继续",
				RetiredDeleteNeedsAttention,
				nil,
			)
			return
		}
		job.setStep(RetiredDeleteStepStageDirectory, StepRunning, "", m.now().UTC())
		_ = m.saveRetiredDeletion(job)
		if plan.quarantineExists {
			if err := m.stageRetiredDirectory(plan.stagePath, record.operation.QuarantinePath); err != nil {
				m.finishRetiredDeleteFailure(job, RetiredDeleteStepStageDirectory, err.Error(), RetiredDeleteFailed, err)
				return
			}
			job.StagedPath = plan.stagePath
			job.setStep(RetiredDeleteStepStageDirectory, StepSucceeded, "隔离目录已原子移入暂存区", m.now().UTC())
		} else {
			job.StagedPath = plan.stagePath
			job.setStep(RetiredDeleteStepStageDirectory, StepSkipped, "检测到上次任务已暂存隔离目录", m.now().UTC())
		}
		if err := m.saveRetiredDeletion(job); err != nil {
			return
		}
	} else {
		job.setStep(RetiredDeleteStepStageDirectory, StepSkipped, "隔离目录已不存在", m.now().UTC())
		if err := m.saveRetiredDeletion(job); err != nil {
			return
		}
	}

	job.setStep(RetiredDeleteStepRemoveDirectory, StepRunning, "", m.now().UTC())
	_ = m.saveRetiredDeletion(job)
	stagePath := strings.TrimSpace(job.StagedPath)
	if stagePath != "" {
		exists, inspectErr := pathExists(stagePath)
		if inspectErr != nil {
			m.finishRetiredDeleteFailure(job, RetiredDeleteStepRemoveDirectory, inspectErr.Error(), RetiredDeleteFailed, inspectErr)
			return
		}
		if exists {
			if err := m.removeRetiredTree(stagePath); err != nil {
				m.finishRetiredDeleteFailure(job, RetiredDeleteStepRemoveDirectory, err.Error(), RetiredDeleteFailed, err)
				return
			}
			job.setStep(RetiredDeleteStepRemoveDirectory, StepSucceeded, "暂存目录及其文件已永久删除", m.now().UTC())
		} else {
			job.setStep(RetiredDeleteStepRemoveDirectory, StepSkipped, "暂存目录已不存在", m.now().UTC())
		}
	} else {
		job.setStep(RetiredDeleteStepRemoveDirectory, StepSkipped, "没有待删除的暂存目录", m.now().UTC())
	}
	if err := m.saveRetiredDeletion(job); err != nil {
		return
	}

	job.setStep(RetiredDeleteStepRemoveArchive, StepRunning, "", m.now().UTC())
	_ = m.saveRetiredDeletion(job)
	archiveExists, err := pathIsRegularFile(job.ArchivePath)
	if err != nil {
		m.finishRetiredDeleteFailure(job, RetiredDeleteStepRemoveArchive, err.Error(), RetiredDeleteFailed, err)
		return
	}
	if archiveExists {
		if err := m.removeRetiredFile(job.ArchivePath); err != nil {
			m.finishRetiredDeleteFailure(job, RetiredDeleteStepRemoveArchive, err.Error(), RetiredDeleteFailed, err)
			return
		}
		job.setStep(RetiredDeleteStepRemoveArchive, StepSucceeded, "归档清单已永久删除", m.now().UTC())
	} else if latest != nil && deletionStepStatus(latest, RetiredDeleteStepRemoveArchive) == StepSucceeded {
		job.setStep(RetiredDeleteStepRemoveArchive, StepSkipped, "检测到上次任务已删除归档清单", m.now().UTC())
	} else {
		m.finishRetiredDeleteFailure(
			job,
			RetiredDeleteStepRemoveArchive,
			"归档清单不存在，且没有可核实的删除记录",
			RetiredDeleteNeedsAttention,
			nil,
		)
		return
	}
	if err := m.saveRetiredDeletion(job); err != nil {
		return
	}

	job.setStep(RetiredDeleteStepRemoveState, StepRunning, "", m.now().UTC())
	_ = m.saveRetiredDeletion(job)
	if err := m.removeRetiredFile(job.StatePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		m.finishRetiredDeleteFailure(job, RetiredDeleteStepRemoveState, err.Error(), RetiredDeleteNeedsAttention, err)
		return
	}
	job.setStep(RetiredDeleteStepRemoveState, StepSucceeded, "退役记录已删除", m.now().UTC())
	completed := m.now().UTC()
	job.State = RetiredDeleteSucceeded
	job.CompletedAt = &completed
	job.Error = ""
	if err := m.saveRetiredDeletion(job); err != nil {
		return
	}
	_ = m.writeRetiredDeleteAudit(job, "succeeded", "隔离目录、归档清单和退役记录已永久删除")
}

func (m *Manager) previousRetiredDeletion(job *retiredDeletionRecord) (*retiredDeletionRecord, error) {
	jobs, err := m.loadRetiredDeletions()
	if err != nil {
		return nil, err
	}
	var latest *retiredDeletionRecord
	for _, candidate := range jobs {
		if strings.EqualFold(candidate.ID, job.ID) || !strings.EqualFold(candidate.Key, job.Key) {
			continue
		}
		if latest == nil || candidate.UpdatedAt.After(latest.UpdatedAt) {
			latest = candidate
		}
	}
	return latest, nil
}

func (m *Manager) stageRetiredDirectory(stagePath, quarantinePath string) error {
	if !m.sameVolume(stagePath, quarantinePath) {
		return errors.New("暂存区和隔离目录不在同一磁盘卷")
	}
	parent := filepath.Dir(stagePath)
	if err := m.prepareSecureDirectory(parent); err != nil {
		return fmt.Errorf("准备暂存删除目录失败：%w", err)
	}
	if reparse, err := pathHasReparsePoint(parent); err != nil {
		return fmt.Errorf("检查暂存目录重解析点失败：%w", err)
	} else if reparse {
		return errors.New("暂存目录包含重解析点，拒绝删除")
	}
	exists, err := pathExists(stagePath)
	if err != nil {
		return fmt.Errorf("检查暂存目标失败：%w", err)
	}
	if exists {
		return errors.New("暂存目标已存在，拒绝覆盖")
	}
	if err := m.movePath(quarantinePath, stagePath); err != nil {
		return fmt.Errorf("将隔离目录移入暂存区失败：%w", err)
	}
	return nil
}

func (m *Manager) removeRetiredTree(path string) error {
	if m.removeTree != nil {
		return m.removeTree(path)
	}
	if err := rejectReparseTree(path); err != nil {
		return fmt.Errorf("删除前检查目录失败：%w", err)
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("永久删除目录失败：%w", err)
	}
	return nil
}

func (m *Manager) removeRetiredFile(path string) error {
	if m.removeFile != nil {
		return m.removeFile(path)
	}
	return os.Remove(path)
}

func rejectReparseTree(root string) error {
	reparse, err := pathHasReparsePoint(root)
	if err != nil {
		return err
	}
	if reparse {
		return errors.New("目录或其上级包含重解析点")
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entryIsReparsePoint(path) {
			return fmt.Errorf("%s 是符号链接、junction 或其他重解析点", path)
		}
		return nil
	})
}

func (m *Manager) preflightRetiredDelete(
	ctx context.Context,
	record retiredRecord,
	request RetiredDeleteRequest,
	previous *retiredDeletionRecord,
	jobID string,
) (retiredDeletePlan, error) {
	operation := record.operation
	if operation == nil || operation.State != OperationCompleted {
		return retiredDeletePlan{}, newError(
			"retired_delete_unavailable",
			"只有已完成卸载且状态一致的记录才能永久删除",
			nil,
		)
	}
	if !strings.EqualFold(strings.TrimSpace(request.ConfirmID), operation.ID) {
		return retiredDeletePlan{}, newError(
			"stale_snapshot",
			"输入的服务 ID 与退役记录不一致，请刷新后重试",
			nil,
		)
	}
	if !sameSnapshotPath(request.QuarantinePath, operation.QuarantinePath) ||
		!sameSnapshotPath(request.ArchivePath, operation.ArchivePath) ||
		!request.OperationUpdatedAt.Equal(operation.UpdatedAt) {
		return retiredDeletePlan{}, newError(
			"stale_snapshot",
			"退役记录在页面打开后已发生变化，请刷新后重试",
			nil,
		)
	}
	if record.statePath != m.operationPath(operation.ID) {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "退役状态文件路径不匹配", nil)
	}
	stateExists, err := pathIsRegularFile(record.statePath)
	if err != nil {
		return retiredDeletePlan{}, newError("retired_state_unavailable", "无法检查退役状态文件", err)
	}
	if !stateExists {
		return retiredDeletePlan{}, newError("retired_not_found", "退役记录状态文件已不存在", nil)
	}

	quarantine, problem := cleanLocalPath(operation.QuarantinePath, false)
	if problem != "" {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "隔离目录路径不安全："+problem, nil)
	}
	root := m.expectedQuarantineRoot(operation.Directory)
	root, problem = cleanLocalPath(root, false)
	if problem != "" || !strings.EqualFold(filepath.Dir(quarantine), root) {
		return retiredDeletePlan{}, newError(
			"unsafe_retired_path",
			"隔离目录不在该服务所在卷的 _superwisdom-retired 下",
			nil,
		)
	}
	key := filepath.Base(quarantine)
	if !strings.EqualFold(key, record.key) || !validQuarantineBasename(operation.ID, key) {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "隔离目录名称与退役记录不匹配", nil)
	}
	if !m.sameVolume(quarantine, operation.Directory) {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "隔离目录与项目目录不在同一磁盘卷", nil)
	}
	if reparse, err := pathHasReparsePoint(quarantine); err != nil {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "无法检查隔离目录重解析点", err)
	} else if reparse {
		return retiredDeletePlan{}, newError(
			"unsafe_retired_path",
			"隔离目录或其上级包含符号链接、junction 或其他重解析点",
			nil,
		)
	}

	archive, problem := cleanLocalPath(operation.ArchivePath, false)
	if problem != "" || !strings.EqualFold(filepath.Dir(archive), m.retiredDir) {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "归档清单不在 SuperWisdom 归档目录内", nil)
	}
	if !strings.EqualFold(filepath.Base(archive), key+".json") {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "归档清单名称与退役记录不匹配", nil)
	}
	if reparse, err := pathHasReparsePoint(m.retiredDir); err != nil {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "无法检查归档目录重解析点", err)
	} else if reparse {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "归档目录包含重解析点", nil)
	}

	if m.isProtected(operation.Target) {
		return retiredDeletePlan{}, newError("protected", "该 Windows 服务受保护，不能永久删除退役记录", nil)
	}
	originalExists, err := pathExists(operation.Directory)
	if err != nil {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "无法检查原项目目录", err)
	}
	if originalExists {
		return retiredDeletePlan{}, newError(
			"retired_delete_unavailable",
			"原项目目录重新出现，不能删除隔离副本",
			nil,
		)
	}
	if message, err := m.retiredActiveConflict(operation); err != nil || message != "" {
		if err != nil {
			return retiredDeletePlan{}, newError("retired_state_unavailable", "无法检查活动服务", err)
		}
		return retiredDeletePlan{}, newError("retired_delete_unavailable", message, nil)
	}
	status := m.control.Status(ctx, operation.Target)
	if !status.Missing {
		message := status.Error
		if message == "" {
			message = "同名 Windows 服务仍然存在"
		}
		return retiredDeletePlan{}, newError("retired_delete_unavailable", message, nil)
	}

	quarantineExists, err := pathIsDirectory(quarantine)
	if err != nil {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "无法检查隔离目录", err)
	}
	if quarantineExists {
		if err := rejectReparseTree(quarantine); err != nil {
			return retiredDeletePlan{}, newError("unsafe_retired_path", "隔离目录不安全："+err.Error(), err)
		}
	}
	plan := retiredDeletePlan{quarantineExists: quarantineExists}
	stageRoot := filepath.Join(root, "_superwisdom-delete")
	stagePath := ""
	if previous != nil && previous.StagedPath != "" {
		candidate, candidateProblem := cleanLocalPath(previous.StagedPath, false)
		if candidateProblem == "" &&
			strings.EqualFold(filepath.Dir(candidate), stageRoot) &&
			strings.HasPrefix(strings.ToLower(filepath.Base(candidate)), strings.ToLower(key)+"-") {
			stagePath = candidate
		}
	}
	if stagePath == "" {
		stagePath = filepath.Join(stageRoot, key+"-"+jobID)
	}
	plan.stagePath = stagePath
	stageExists, err := pathIsDirectory(stagePath)
	if err != nil {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "无法检查暂存目录", err)
	}
	plan.stageExists = stageExists
	if stageExists {
		if err := rejectReparseTree(stagePath); err != nil {
			return retiredDeletePlan{}, newError("unsafe_retired_path", "暂存目录不安全："+err.Error(), err)
		}
	}
	if quarantineExists && stageExists {
		return retiredDeletePlan{}, newError(
			"needs_attention",
			"隔离目录和暂存目录同时存在，需要人工检查",
			nil,
		)
	}

	archiveExists, err := pathIsRegularFile(archive)
	if err != nil {
		return retiredDeletePlan{}, newError("unsafe_retired_path", "无法检查归档清单", err)
	}
	if archiveExists {
		if reparse, err := pathHasReparsePoint(archive); err != nil {
			return retiredDeletePlan{}, newError("unsafe_retired_path", "无法检查归档清单重解析点", err)
		} else if reparse {
			return retiredDeletePlan{}, newError("unsafe_retired_path", "归档清单是重解析点", nil)
		}
	}

	priorArchiveRemoved := previous != nil &&
		deletionStepStatus(previous, RetiredDeleteStepRemoveArchive) == StepSucceeded
	if !archiveExists && !priorArchiveRemoved {
		return retiredDeletePlan{}, newError(
			"needs_attention",
			"归档清单不存在，且没有可核实的删除记录",
			nil,
		)
	}
	priorDirectoryRemoved := previous != nil &&
		(deletionStepStatus(previous, RetiredDeleteStepRemoveDirectory) == StepSucceeded ||
			deletionStepStatus(previous, RetiredDeleteStepStageDirectory) == StepSucceeded)
	if !quarantineExists && !stageExists {
		if !priorDirectoryRemoved {
			return retiredDeletePlan{}, newError(
				"needs_attention",
				"隔离目录和暂存目录都不存在，且没有可核实的删除记录",
				nil,
			)
		}
		plan.directoryRemoved = true
	}
	plan.archiveRemoved = !archiveExists
	return plan, nil
}

func (m *Manager) retiredActiveConflict(operation *operationRecord) (string, error) {
	entries, err := os.ReadDir(m.servicesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	expectedManifest := strings.ToLower(operation.ID) + ".json"
	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(entry.Name(), expectedManifest) {
			return "服务清单重新出现，不能永久删除退役记录", nil
		}
	}
	loaded := registry.LoadDir(m.servicesDir)
	for _, service := range loaded.Services {
		if strings.EqualFold(service.Manifest.ID, operation.ID) ||
			strings.EqualFold(service.Manifest.Control.Service, operation.Target) {
			return "同一服务或 Windows 服务目标仍有活动清单，不能永久删除", nil
		}
	}
	return "", nil
}

func (m *Manager) completedRetiredRecords() ([]retiredRecord, error) {
	entries, err := os.ReadDir(m.stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, newError("retired_state_unavailable", "无法读取退役记录目录", err)
	}
	records := make([]retiredRecord, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") ||
			strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		statePath := filepath.Join(m.stateDir, entry.Name())
		data, readErr := os.ReadFile(statePath)
		if readErr != nil {
			continue
		}
		var operation operationRecord
		if json.Unmarshal(data, &operation) != nil ||
			operation.Version != operationRecordVersion ||
			operation.State != OperationCompleted ||
			!safeID(operation.ID) ||
			!strings.EqualFold(strings.TrimSuffix(entry.Name(), ".json"), operation.ID) {
			continue
		}
		key := filepath.Base(filepath.Clean(operation.QuarantinePath))
		if key == "" || key == "." || !safeRetiredKey(key) ||
			!validQuarantineBasename(operation.ID, key) {
			continue
		}
		records = append(records, retiredRecord{
			operation: &operation,
			statePath: statePath,
			key:       key,
		})
	}
	return records, nil
}

func (m *Manager) loadCompletedRetired(key string) (retiredRecord, error) {
	key = strings.TrimSpace(key)
	if !safeRetiredKey(key) {
		return retiredRecord{}, newError("retired_not_found", "没有找到该退役记录", nil)
	}
	records, err := m.completedRetiredRecords()
	if err != nil {
		return retiredRecord{}, err
	}
	for _, record := range records {
		if strings.EqualFold(record.key, key) {
			return record, nil
		}
	}
	return retiredRecord{}, newError("retired_not_found", "没有找到该退役记录", nil)
}

func safeRetiredKey(value string) bool {
	return value != "" && len(value) <= 240 &&
		filepath.Base(value) == value &&
		!strings.ContainsAny(value, `/\`) &&
		value != "." && value != ".."
}

func validQuarantineBasename(id, base string) bool {
	prefix := strings.ToLower(id) + "-"
	if !strings.HasPrefix(strings.ToLower(base), prefix) || len(base) <= len(prefix) {
		return false
	}
	suffix := base[len(prefix):]
	if !strings.HasSuffix(suffix, "Z") {
		return false
	}
	core := strings.TrimSuffix(suffix, "Z")
	if len(core) < 15 {
		return false
	}
	if _, err := time.Parse("20060102T150405", core[:15]); err != nil {
		return false
	}
	fraction := core[15:]
	if fraction == "" {
		return true
	}
	if !strings.HasPrefix(fraction, ".") || len(fraction) < 2 || len(fraction) > 10 {
		return false
	}
	for _, char := range fraction[1:] {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func sameCleanPath(left, right string) bool {
	leftClean, leftProblem := cleanLocalPath(left, false)
	rightClean, rightProblem := cleanLocalPath(right, false)
	return leftProblem == "" && rightProblem == "" && strings.EqualFold(leftClean, rightClean)
}

func sameSnapshotPath(left, right string) bool {
	return left != "" && right != "" &&
		strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

func newRetiredDeletionID(now time.Time) string {
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return "retired-delete-" + now.UTC().Format("20060102T150405.000000000Z")
	}
	return "retired-delete-" + now.UTC().Format("20060102T150405") + "-" + hex.EncodeToString(random)
}

func safeRetiredDeletionID(value string) bool {
	if !strings.HasPrefix(value, "retired-delete-") || len(value) > 120 {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') &&
			(char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') &&
			char != '-' && char != '.' {
			return false
		}
	}
	return filepath.Base(value) == value
}

func deletionStepStatus(job *retiredDeletionRecord, name string) string {
	if job == nil {
		return ""
	}
	for _, step := range job.Steps {
		if step.Name == name {
			return step.Status
		}
	}
	return ""
}

func (r *retiredDeletionRecord) setStep(name, status, message string, now time.Time) {
	for index := range r.Steps {
		if r.Steps[index].Name == name {
			r.Steps[index].Status = status
			r.Steps[index].Message = message
			r.Steps[index].At = now
			return
		}
	}
	r.Steps = append(r.Steps, StepResult{Name: name, Status: status, Message: message, At: now})
}

func (m *Manager) finishRetiredDeleteFailure(
	job *retiredDeletionRecord,
	step string,
	message string,
	state string,
	cause error,
) {
	now := m.now().UTC()
	if step != "" {
		job.setStep(step, StepFailed, message, now)
	}
	job.State = state
	job.Error = message
	if err := m.saveRetiredDeletion(job); err != nil {
		return
	}
	_ = m.writeRetiredDeleteAudit(job, state, message)
	_ = cause
}

func (m *Manager) retiredDeletionPath(jobID string) string {
	return filepath.Join(m.retiredDeleteDir, strings.ToLower(jobID)+".json")
}

func (m *Manager) saveRetiredDeletion(job *retiredDeletionRecord) error {
	if job == nil {
		return errors.New("retired deletion record is required")
	}
	if !safeRetiredDeletionID(job.ID) {
		return errors.New("retired deletion job id is invalid")
	}
	m.retiredStateMu.Lock()
	defer m.retiredStateMu.Unlock()

	if err := m.prepareSecureDirectory(m.retiredDeleteDir); err != nil {
		return fmt.Errorf("prepare retired deletion state directory: %w", err)
	}
	job.Version = retiredDeletionRecordVersion
	job.UpdatedAt = m.now().UTC()
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return fmt.Errorf("encode retired deletion state: %w", err)
	}
	data = append(data, '\n')
	temp, err := os.CreateTemp(m.retiredDeleteDir, "."+job.ID+".*.tmp")
	if err != nil {
		return fmt.Errorf("create retired deletion state: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("set retired deletion state permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write retired deletion state: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync retired deletion state: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close retired deletion state: %w", err)
	}
	if err := atomicReplace(tempName, m.retiredDeletionPath(job.ID)); err != nil {
		return fmt.Errorf("replace retired deletion state: %w", err)
	}
	return nil
}

func (m *Manager) loadRetiredDeletion(jobID string) (*retiredDeletionRecord, error) {
	if !safeRetiredDeletionID(jobID) {
		return nil, newError("retired_deletion_not_found", "没有找到该永久删除任务", nil)
	}
	m.retiredStateMu.RLock()
	defer m.retiredStateMu.RUnlock()

	data, err := os.ReadFile(m.retiredDeletionPath(jobID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, newError("retired_deletion_not_found", "没有找到该永久删除任务", nil)
	}
	if err != nil {
		return nil, newError("retired_delete_state_unavailable", "无法读取永久删除任务", err)
	}
	var job retiredDeletionRecord
	if err := json.Unmarshal(data, &job); err != nil {
		return nil, newError("retired_delete_state_corrupt", "永久删除任务状态文件已损坏", err)
	}
	if job.Version != retiredDeletionRecordVersion || !strings.EqualFold(job.ID, jobID) ||
		!safeRetiredKey(job.Key) || !safeID(job.ServiceID) {
		return nil, newError("retired_delete_state_corrupt", "永久删除任务状态文件版本或标识不匹配", nil)
	}
	return &job, nil
}

func (m *Manager) loadRetiredDeletions() ([]*retiredDeletionRecord, error) {
	entries, err := os.ReadDir(m.retiredDeleteDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, newError("retired_delete_state_unavailable", "无法读取永久删除任务目录", err)
	}
	result := make([]*retiredDeletionRecord, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") ||
			strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		jobID := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		job, loadErr := m.loadRetiredDeletion(jobID)
		if loadErr != nil {
			continue
		}
		result = append(result, job)
	}
	return result, nil
}

func latestRetiredDeletions(jobs []*retiredDeletionRecord) map[string]*retiredDeletionRecord {
	result := make(map[string]*retiredDeletionRecord)
	for _, job := range jobs {
		key := strings.ToLower(job.Key)
		current := result[key]
		if current == nil || job.UpdatedAt.After(current.UpdatedAt) ||
			(job.UpdatedAt.Equal(current.UpdatedAt) && job.ID > current.ID) {
			result[key] = job
		}
	}
	return result
}

func (m *Manager) recoverInterruptedRetiredDeletes() error {
	jobs, err := m.loadRetiredDeletions()
	if err != nil {
		return err
	}
	now := m.now().UTC()
	for _, job := range jobs {
		if job.State == RetiredDeleteQueued || job.State == RetiredDeleteRunning {
			for index := range job.Steps {
				if job.Steps[index].Status == StepRunning {
					job.Steps[index].Status = StepFailed
					job.Steps[index].Message = "控制台在任务执行期间停止"
					job.Steps[index].At = now
				}
			}
			job.State = RetiredDeleteNeedsAttention
			job.Error = "控制台在永久删除期间停止；文件保持现状，请检查步骤后手动重试"
			if err := m.saveRetiredDeletion(job); err != nil {
				return err
			}
			continue
		}
		if job.State == RetiredDeleteSucceeded && job.CompletedAt != nil &&
			now.Sub(job.CompletedAt.UTC()) > retiredDeletionSuccessTTL {
			_ = os.Remove(m.retiredDeletionPath(job.ID))
		}
	}
	return nil
}

func (m *Manager) writeRetiredDeleteAudit(
	job *retiredDeletionRecord,
	result string,
	message string,
) error {
	if m.audit == nil {
		return nil
	}
	details := map[string]string{
		"key":              job.Key,
		"target":           job.Target,
		"quarantinePath":   job.QuarantinePath,
		"archivePath":      job.ArchivePath,
		"statePath":        job.StatePath,
		"stagedPath":       job.StagedPath,
		"operationState":   job.State,
		"operationUpdated": job.OperationUpdatedAt.Format(time.RFC3339Nano),
		"trigger":          effectiveRetiredTrigger(job.Trigger),
	}
	for _, step := range job.Steps {
		value := step.Status
		if step.Message != "" {
			value += ": " + step.Message
		}
		details["step."+step.Name] = value
	}
	return m.audit.Write(audit.Event{
		Actor:       job.Actor,
		RemoteIP:    job.RemoteIP,
		Action:      "retired-delete",
		ServiceID:   job.ServiceID,
		ServiceName: job.ServiceName,
		Result:      result,
		Message:     message,
		Details:     details,
	})
}

func retiredDeleteError(
	job *retiredDeletionRecord,
	code string,
	message string,
	cause error,
) *Error {
	result := newError(code, message, cause)
	result.Deletion = job.view()
	return result
}
