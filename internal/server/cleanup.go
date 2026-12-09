package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/deploy"
	"github.com/wisdomLei/superwisdom-panel/internal/management"
)

type cleanupRequest struct {
	ConfirmID  string   `json:"confirmId"`
	BackupKeep int      `json:"backupKeep"`
	Operations []string `json:"operations"`
}

type cleanupJobsView struct {
	Count int                 `json:"count"`
	Bytes int64               `json:"bytes"`
	Jobs  []deploy.CleanupJob `json:"jobs"`
}

type cleanupBackupsView struct {
	Applicable    bool                   `json:"applicable"`
	Reason        string                 `json:"reason,omitempty"`
	Keep          int                    `json:"keep"`
	EligibleCount int                    `json:"eligibleCount"`
	EligibleBytes int64                  `json:"eligibleBytes"`
	Entries       []deploy.CleanupBackup `json:"entries"`
}

type cleanupPreviewResponse struct {
	ServiceID      string                    `json:"serviceId"`
	ServiceName    string                    `json:"serviceName"`
	Target         string                    `json:"target"`
	InstallRoot    string                    `json:"installRoot,omitempty"`
	Protected      bool                      `json:"protected"`
	Blocked        bool                      `json:"blocked"`
	Reasons        []string                  `json:"reasons"`
	BackupKeep     int                       `json:"backupKeep"`
	ReleaseJobRefs bool                      `json:"releaseJobRefs"`
	FailedJobs     cleanupJobsView           `json:"failedJobs"`
	Logs           management.LogCleanupPlan `json:"logs"`
	Backups        cleanupBackupsView        `json:"backups"`
}

type cleanupResultResponse struct {
	ServiceID  string                       `json:"serviceId"`
	State      string                       `json:"state"`
	Message    string                       `json:"message"`
	FailedJobs *deploy.JobCleanupResult     `json:"failedJobs,omitempty"`
	Logs       *management.LogCleanupResult `json:"logs,omitempty"`
	Backups    *deploy.BackupCleanupResult  `json:"backups,omitempty"`
}

func (s *Server) cleanupPreview(writer http.ResponseWriter, request *http.Request) {
	if _, ok := s.requireDeploymentAdmin(writer, request, false); !ok {
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "cleanup_unavailable", "管理功能未启用")
		return
	}
	keep, ok := cleanupBackupKeep(request.URL.Query().Get("backupKeep"))
	if !ok {
		writeError(writer, http.StatusBadRequest, "invalid_backup_keep", "保留份数必须在 1 到 10 之间")
		return
	}
	releaseJobRefs := request.URL.Query().Get("releaseJobRefs") == "1"
	preview, err, status := s.buildCleanupPreview(request.Context(), request.PathValue("id"), keep, releaseJobRefs)
	if err != nil {
		s.writeCleanupError(writer, request, err, status)
		return
	}
	writeJSON(writer, http.StatusOK, preview)
}

func (s *Server) cleanupApply(writer http.ResponseWriter, request *http.Request) {
	session, ok := s.requireDeploymentAdmin(writer, request, true)
	if !ok {
		return
	}
	if s.management == nil {
		writeError(writer, http.StatusServiceUnavailable, "cleanup_unavailable", "管理功能未启用")
		return
	}
	if !s.catalog.ControlEnabled() {
		writeError(writer, http.StatusForbidden, "control_disabled", "控制功能未启用")
		return
	}
	if !requireJSON(writer, request) {
		return
	}
	var payload cleanupRequest
	if err := decodeJSONBody(writer, request, &payload); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_request", "请求内容无效")
		return
	}
	id := request.PathValue("id")
	if !strings.EqualFold(strings.TrimSpace(payload.ConfirmID), id) {
		writeError(writer, http.StatusBadRequest, "invalid_request", "输入的服务 ID 不匹配")
		return
	}
	operations, ok := normalizeCleanupOperations(payload.Operations)
	if !ok {
		writeError(writer, http.StatusBadRequest, "no_operations", "请至少选择一项清理操作")
		return
	}
	keep, valid := cleanupBackupKeep(strconv.Itoa(payload.BackupKeep))
	if !valid {
		writeError(writer, http.StatusBadRequest, "invalid_backup_keep", "保留份数必须在 1 到 10 之间")
		return
	}
	releaseJobRefs := containsOperation(operations, deploy.CleanupOperationJobs)
	preview, err, status := s.buildCleanupPreview(request.Context(), id, keep, releaseJobRefs)
	if err != nil {
		s.writeCleanupError(writer, request, err, status)
		return
	}
	if preview.Protected {
		writeError(writer, http.StatusForbidden, "protected", "受保护的服务不能执行清理")
		return
	}
	if preview.Blocked {
		writeError(writer, http.StatusConflict, "cleanup_blocked", strings.Join(preview.Reasons, "；"))
		return
	}

	attempt := audit.Event{
		Actor:       session.Username,
		RemoteIP:    remoteIP(request),
		Action:      "service-cleanup",
		ServiceID:   preview.ServiceID,
		ServiceName: preview.ServiceName,
		Result:      "attempted",
		Message:     "开始清理维护数据",
		Details: map[string]string{
			"operations": strings.Join(operations, ","),
			"backupKeep": strconv.Itoa(keep),
		},
	}
	if s.audit != nil {
		if err := s.audit.Write(attempt); err != nil {
			s.internalError(writer, request, err)
			return
		}
	}

	result := cleanupResultResponse{ServiceID: preview.ServiceID}
	var problems []string
	if containsOperation(operations, deploy.CleanupOperationJobs) {
		jobs, err := s.deployment.CleanupFailedJobs(preview.ServiceID)
		if err != nil {
			problems = append(problems, "删除失败记录："+err.Error())
		} else {
			result.FailedJobs = &jobs
		}
	}
	if containsOperation(operations, deploy.CleanupOperationBackups) {
		backups, err := s.deployment.CleanupBackups(preview.ServiceID, preview.InstallRoot, keep)
		if err != nil {
			problems = append(problems, "清理备份："+err.Error())
		} else {
			result.Backups = &backups
		}
	}
	if containsOperation(operations, deploy.CleanupOperationLogs) {
		logs, err := s.management.CleanupLogs(request.Context(), preview.ServiceID)
		if err != nil {
			problems = append(problems, "清理日志："+err.Error())
		} else {
			result.Logs = &logs
		}
	}

	result.State, result.Message = cleanupOutcome(result, problems)
	final := audit.Event{
		Actor:       session.Username,
		RemoteIP:    remoteIP(request),
		Action:      "service-cleanup",
		ServiceID:   preview.ServiceID,
		ServiceName: preview.ServiceName,
		Result:      result.State,
		Message:     result.Message,
		Details: map[string]string{
			"operations": strings.Join(operations, ","),
			"backupKeep": strconv.Itoa(keep),
		},
	}
	if result.FailedJobs != nil {
		final.Details["failedJobs.deleted"] = strconv.Itoa(result.FailedJobs.Deleted)
	}
	if result.Logs != nil {
		final.Details["logs.cleared"] = strconv.Itoa(result.Logs.Cleared)
		final.Details["logs.skipped"] = strconv.Itoa(len(result.Logs.Skipped) + len(result.Logs.Failed))
	}
	if result.Backups != nil {
		final.Details["backups.deleted"] = strconv.Itoa(result.Backups.Deleted)
		final.Details["backups.failed"] = strconv.Itoa(len(result.Backups.Failed))
	}
	if s.audit != nil {
		if err := s.audit.Write(final); err != nil {
			s.internalError(writer, request, err)
			return
		}
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) buildCleanupPreview(
	ctx context.Context,
	id string,
	keep int,
	releaseJobRefs bool,
) (cleanupPreviewResponse, error, int) {
	preview := cleanupPreviewResponse{
		BackupKeep:     keep,
		ReleaseJobRefs: releaseJobRefs,
		Reasons:        []string{},
		FailedJobs:     cleanupJobsView{Jobs: []deploy.CleanupJob{}},
		Backups:        cleanupBackupsView{Entries: []deploy.CleanupBackup{}},
	}
	info, err := s.management.Info(ctx, id, false)
	if err != nil {
		return preview, err, 0
	}
	preview.ServiceID = info.ID
	preview.Target = info.Target
	preview.InstallRoot = info.Directory
	preview.Protected = info.Protected
	if item, _, found := s.catalog.FindManifest(id); found {
		preview.ServiceName = item.Name
	}
	if info.Operation != nil && info.Operation.State != management.OperationCompleted {
		preview.Blocked = true
		preview.Reasons = append(preview.Reasons, "该服务有未完成的卸载操作")
	}

	plan, err := s.deployment.PlanCleanup(id, info.Directory, keep, releaseJobRefs)
	if err != nil {
		return preview, err, 0
	}
	if plan.Active {
		preview.Blocked = true
		preview.Reasons = append(preview.Reasons, "部署正在执行")
	}
	if len(plan.InFlightJobIDs) > 0 {
		preview.Blocked = true
		preview.Reasons = append(preview.Reasons, "存在等待执行或正在执行的部署任务")
	}

	preview.FailedJobs.Jobs = plan.FailedJobs
	for _, job := range plan.FailedJobs {
		preview.FailedJobs.Count++
		preview.FailedJobs.Bytes += job.PackageBytes
	}
	preview.Backups = cleanupBackupsView{
		Applicable: plan.BackupsApplicable,
		Reason:     plan.BackupsReason,
		Keep:       plan.BackupKeep,
		Entries:    plan.Backups,
	}
	for _, entry := range plan.Backups {
		if entry.Eligible {
			preview.Backups.EligibleCount++
			preview.Backups.EligibleBytes += entry.Bytes
		}
	}

	logs, err := s.management.PlanLogCleanup(ctx, id)
	if err != nil {
		return preview, err, 0
	}
	preview.Logs = logs
	return preview, nil, 0
}

func cleanupBackupKeep(raw string) (int, bool) {
	if strings.TrimSpace(raw) == "" {
		return deploy.CleanupDefaultBackupKeep, true
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < 1 || value > deploy.CleanupMaxBackupKeep {
		return 0, false
	}
	return value, true
}

func normalizeCleanupOperations(values []string) ([]string, bool) {
	seen := make(map[string]struct{}, len(values))
	operations := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		switch value {
		case deploy.CleanupOperationJobs, deploy.CleanupOperationLogs, deploy.CleanupOperationBackups:
		default:
			return nil, false
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		operations = append(operations, value)
	}
	if len(operations) == 0 {
		return nil, false
	}
	return operations, true
}

func containsOperation(operations []string, target string) bool {
	for _, value := range operations {
		if value == target {
			return true
		}
	}
	return false
}

func cleanupOutcome(result cleanupResultResponse, problems []string) (string, string) {
	var parts []string
	issues := len(problems)
	if result.FailedJobs != nil {
		parts = append(parts, "删除 "+strconv.Itoa(result.FailedJobs.Deleted)+" 条失败记录")
		if len(result.FailedJobs.PackageErrors) > 0 {
			issues += len(result.FailedJobs.PackageErrors)
		}
	}
	if result.Backups != nil {
		parts = append(parts, "删除 "+strconv.Itoa(result.Backups.Deleted)+" 个旧备份")
		issues += len(result.Backups.Failed)
	}
	if result.Logs != nil {
		parts = append(parts, "清空 "+strconv.Itoa(result.Logs.Cleared)+" 个日志文件")
		issues += len(result.Logs.Skipped) + len(result.Logs.Failed)
	}
	if len(parts) == 0 {
		parts = append(parts, "没有执行任何清理项")
	}
	message := strings.Join(parts, "，")
	if issues > 0 {
		message += "；" + strconv.Itoa(issues) + " 项未完成"
	}
	if len(problems) > 0 {
		message += "；" + strings.Join(problems, "；")
	}
	switch {
	case len(problems) > 0 && !hasCleanupSuccess(result):
		return "failed", message
	case issues > 0 || len(problems) > 0:
		return "partial", message
	default:
		return "succeeded", message
	}
}

func hasCleanupSuccess(result cleanupResultResponse) bool {
	if result.FailedJobs != nil && result.FailedJobs.Deleted > 0 {
		return true
	}
	if result.Backups != nil && result.Backups.Deleted > 0 {
		return true
	}
	if result.Logs != nil && result.Logs.Cleared > 0 {
		return true
	}
	return false
}

func (s *Server) writeCleanupError(writer http.ResponseWriter, request *http.Request, err error, status int) {
	var deployErr *deploy.Error
	if errors.As(err, &deployErr) {
		s.writeDeployError(writer, request, err)
		return
	}
	var managementErr *management.Error
	if errors.As(err, &managementErr) {
		s.writeManagementError(writer, request, err)
		return
	}
	if status != 0 {
		writeError(writer, status, "cleanup_failed", err.Error())
		return
	}
	s.internalError(writer, request, err)
}
