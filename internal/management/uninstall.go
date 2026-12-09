package management

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/manifest"
)

// Uninstall quarantines a project directory and removes its SuperWisdom.* Windows
// service and manifest. It never deletes project files and never executes
// commands supplied by a manifest.
func (m *Manager) Uninstall(
	ctx context.Context,
	id string,
	request UninstallRequest,
	actor string,
	remoteIP string,
) (Result, error) {
	if !safeID(id) {
		return Result{}, newError("service_not_found", "没有找到该服务", nil)
	}
	lock := m.lockFor(id)
	lock.Lock()
	defer lock.Unlock()

	record, err := m.loadOperation(id)
	if err != nil {
		return Result{}, err
	}

	item, manifestPath, manifestErr := m.loadManifest(id)
	if manifestErr != nil {
		reconciled, result, reconcileErr := m.reconcileMissingManifest(ctx, id, record, actor, remoteIP)
		if reconciled {
			return result, reconcileErr
		}
		return Result{}, manifestErr
	}
	if item.Management == nil {
		return Result{}, newError("management_not_configured", "该服务没有声明项目目录管理信息", nil)
	}

	inspection := m.inspectDirectory(item.Management.Directory)
	if inspection.Problem != "" {
		return Result{}, newError("unsafe_directory", inspection.Problem, nil)
	}
	if message := validateUninstallSnapshot(item, inspection, request); message != "" {
		return Result{}, newError("stale_snapshot", message, nil)
	}

	if record != nil {
		if message := validateOperationSnapshot(record, item, inspection, manifestPath); message != "" {
			return Result{}, newError("operation_conflict", message, nil)
		}
		switch record.State {
		case OperationNeedsAttention:
			return Result{}, m.operationError(
				record,
				"needs_attention",
				"上次卸载需要人工检查，面板不会继续自动操作",
				nil,
			)
		case OperationCompleted:
			return Result{}, m.operationError(
				record,
				"operation_conflict",
				"该服务已完成卸载，但清单仍存在；请先人工核对隔离区、归档清单和 Windows 服务状态",
				nil,
			)
		}
	}

	availability, reason, attention := m.uninstallAvailability(
		ctx,
		item,
		inspection,
		m.matchManagedRoot(inspection.Clean),
		m.isProtected(item.Control.Service),
		record,
	)
	if !availability {
		if attention && record != nil {
			return m.failUninstall(
				record,
				"",
				reason,
				OperationNeedsAttention,
				"needs_attention",
				actor,
				remoteIP,
				nil,
			)
		}
		code := "uninstall_unavailable"
		if m.isProtected(item.Control.Service) {
			code = "protected"
		}
		return Result{}, m.operationError(record, code, reason, nil)
	}

	status := m.control.Status(ctx, item.Control.Service)
	now := m.now().UTC()
	if record == nil {
		record = newOperation(
			item.ID,
			item.Name,
			item.Control.Service,
			inspection.Clean,
			manifestPath,
			filepath.Join(inspection.QuarantineRoot, item.ID+"-"+now.Format("20060102T150405.000000000Z")),
			filepath.Join(m.retiredDir, item.ID+"-"+now.Format("20060102T150405.000000000Z")+".json"),
			status.State == "running" || status.State == "paused",
			now,
		)
		if err := m.saveOperation(record); err != nil {
			return Result{}, m.operationError(record, "state_write_failed", "无法持久化卸载操作，未执行任何变更", err)
		}
	} else {
		if record.ArchivePath == "" {
			record.ArchivePath = filepath.Join(m.retiredDir, filepath.Base(record.ManifestPath))
		}
		if err := m.saveOperation(record); err != nil {
			return Result{}, m.operationError(record, "state_write_failed", "无法更新卸载操作状态", err)
		}
	}

	auditResult := "attempted"
	if len(record.Steps) > 0 && stepStatus(record, StepStop) != StepPending {
		auditResult = "resumed"
	}
	if err := m.writeUninstallAudit(record, actor, remoteIP, auditResult, "开始卸载"); err != nil {
		return Result{}, m.operationError(record, "audit_failed", "审计日志不可写，已拒绝操作", err)
	}

	return m.runUninstall(ctx, record, inspection, actor, remoteIP)
}

func validateUninstallSnapshot(item manifest.Manifest, inspection directoryInspection, request UninstallRequest) string {
	if !strings.EqualFold(strings.TrimSpace(request.ConfirmID), item.ID) {
		return "输入的服务 ID 与当前清单不一致，请刷新后重试"
	}
	if !strings.EqualFold(strings.TrimSpace(request.Directory), inspection.Clean) {
		return "页面中的项目目录已发生变化，请刷新后重试"
	}
	if !strings.EqualFold(strings.TrimSpace(request.Target), item.Control.Service) {
		return "页面中的 Windows 服务已发生变化，请刷新后重试"
	}
	return ""
}

func validateOperationSnapshot(
	record *operationRecord,
	item manifest.Manifest,
	inspection directoryInspection,
	manifestPath string,
) string {
	if record == nil {
		return ""
	}
	if !strings.EqualFold(record.ID, item.ID) ||
		!strings.EqualFold(record.Target, item.Control.Service) ||
		!strings.EqualFold(record.Directory, inspection.Clean) ||
		!strings.EqualFold(record.ManifestPath, manifestPath) {
		return "清单在卸载过程中发生变化，请人工检查现有操作记录"
	}
	if strings.TrimSpace(record.QuarantinePath) == "" {
		return "卸载操作缺少隔离目录记录，请人工检查"
	}
	return ""
}

func (m *Manager) reconcileMissingManifest(
	ctx context.Context,
	id string,
	record *operationRecord,
	actor string,
	remoteIP string,
) (bool, Result, error) {
	if record == nil || !strings.EqualFold(record.ID, id) {
		return false, Result{}, nil
	}
	if record.ArchivePath == "" && record.ManifestPath != "" {
		record.ArchivePath = filepath.Join(m.retiredDir, filepath.Base(record.ManifestPath))
	}
	if record.State == OperationNeedsAttention {
		return true, Result{}, m.operationError(
			record,
			"needs_attention",
			"上次卸载需要人工检查，面板不会继续自动操作",
			nil,
		)
	}

	originalExists, originalErr := pathIsDirectory(record.Directory)
	quarantineExists, quarantineErr := pathIsDirectory(record.QuarantinePath)
	archiveExists, archiveErr := pathIsRegularFile(record.ArchivePath)
	status := m.control.Status(ctx, record.Target)
	inspectionErr := errors.Join(originalErr, quarantineErr, archiveErr)
	consistent := inspectionErr == nil &&
		!originalExists &&
		quarantineExists &&
		archiveExists &&
		status.Missing &&
		m.quarantinePathProblem(record) == ""
	if !consistent {
		message := "清单已丢失，但项目目录、隔离区、归档清单或 Windows 服务状态不一致"
		if inspectionErr != nil {
			message = fmt.Sprintf("清单已丢失，且无法核对卸载结果：%v", inspectionErr)
		}
		now := m.now().UTC()
		record.State = OperationNeedsAttention
		record.Error = message
		setStep(record, StepArchive, StepFailed, message, now)
		if err := m.saveOperation(record); err != nil {
			message += "；同时无法保存需要人工检查的状态"
			record.Error = message
		}
		_ = m.writeUninstallAudit(record, actor, remoteIP, "needs-attention", message)
		return true, Result{}, m.operationError(record, "needs_attention", message, inspectionErr)
	}

	if record.State == OperationCompleted {
		return true, resultFromRecord(record, "卸载已完成"), nil
	}

	if stepStatus(record, StepIngress) != StepSucceeded && m.ingress != nil {
		if _, err := m.ingress.Remove(ctx, record.ID); err != nil {
			message := "清单已归档，但无法移除 nginx 入口：" + err.Error()
			now := m.now().UTC()
			record.State = OperationNeedsAttention
			record.Error = message
			setStep(record, StepIngress, StepFailed, message, now)
			if saveErr := m.saveOperation(record); saveErr != nil {
				message += "；同时无法保存需要人工检查的状态"
				record.Error = message
			}
			_ = m.writeUninstallAudit(record, actor, remoteIP, "needs-attention", message)
			return true, Result{}, m.operationError(record, "needs_attention", message, err)
		}
	}

	now := m.now().UTC()
	setStep(record, StepStop, StepSkipped, "Windows 服务已不存在", now)
	setStep(record, StepMove, StepSucceeded, "项目目录已位于隔离区", now)
	setStep(record, StepDelete, StepSucceeded, "Windows 服务已注销", now)
	setStep(record, StepIngress, StepSkipped, "没有需要移除的 SuperWisdom 站点", now)
	setStep(record, StepArchive, StepSucceeded, "清单已归档", now)
	record.State = OperationCompleted
	record.Error = ""
	if record.CompletedAt == nil {
		completed := now.UTC()
		record.CompletedAt = &completed
	}
	if err := m.saveOperation(record); err != nil {
		return true, Result{}, m.operationError(record, "state_write_failed", "卸载已完成，但无法更新操作记录", err)
	}
	_ = m.writeUninstallAudit(record, actor, remoteIP, "succeeded", "清单已归档，卸载完成")
	return true, resultFromRecord(record, "卸载已完成"), nil
}

func (m *Manager) runUninstall(
	ctx context.Context,
	record *operationRecord,
	inspection directoryInspection,
	actor string,
	remoteIP string,
) (Result, error) {
	if problem := m.quarantinePathProblem(record); problem != "" {
		return m.failUninstall(
			record,
			"",
			problem,
			OperationNeedsAttention,
			"needs_attention",
			actor,
			remoteIP,
			nil,
		)
	}
	originalExists, err := pathIsDirectory(record.Directory)
	if err != nil {
		return m.failUninstall(record, "", "无法检查原项目目录", OperationNeedsAttention, "needs_attention", actor, remoteIP, err)
	}
	quarantineExists, err := pathIsDirectory(record.QuarantinePath)
	if err != nil {
		return m.failUninstall(record, "", "无法检查隔离目录", OperationNeedsAttention, "needs_attention", actor, remoteIP, err)
	}
	if originalExists == quarantineExists {
		message := "项目目录同时出现在原位置和隔离区，或两处都不存在"
		return m.failUninstall(record, "", message, OperationNeedsAttention, "needs_attention", actor, remoteIP, nil)
	}
	moved := quarantineExists
	if moved && stepStatus(record, StepMove) != StepSucceeded {
		if err := m.updateStep(record, StepMove, StepSucceeded, "检测到项目目录已在隔离区"); err != nil {
			return Result{}, m.operationError(record, "state_write_failed", "无法记录目录移动状态", err)
		}
	}
	if !moved && stepStatus(record, StepMove) == StepSucceeded {
		message := "操作记录显示目录已移动，但原目录仍然存在"
		return m.failUninstall(record, "", message, OperationNeedsAttention, "needs_attention", actor, remoteIP, nil)
	}

	if stepStatus(record, StepStop) != StepSucceeded && stepStatus(record, StepStop) != StepSkipped {
		if err := m.stopForUninstall(ctx, record, moved); err != nil {
			return m.failUninstall(record, StepStop, err.Error(), OperationFailed, "uninstall_failed", actor, remoteIP, err)
		}
	}

	if !moved {
		if err := m.moveProjectDirectory(record.Directory, record.QuarantinePath); err != nil {
			return m.failUninstall(record, StepMove, err.Error(), OperationFailed, "uninstall_failed", actor, remoteIP, err)
		}
		moved = true
		record.State = OperationPartial
		if err := m.updateStep(record, StepMove, StepSucceeded, "项目目录已移入隔离区"); err != nil {
			return Result{}, m.operationError(record, "state_write_failed", "目录已移动，但无法更新操作记录", err)
		}
	}

	if stepStatus(record, StepDelete) != StepSucceeded {
		deleteCtx, cancel := context.WithTimeout(ctx, m.actionTimeout)
		deleteErr := m.control.Delete(deleteCtx, record.Target)
		cancel()
		if deleteErr != nil && !errors.Is(deleteErr, control.ErrServiceNotFound) {
			return m.rollbackAfterDeleteFailure(record, deleteErr, actor, remoteIP)
		}
		message := "Windows 服务已注销"
		if errors.Is(deleteErr, control.ErrServiceNotFound) {
			message = "Windows 服务原本已不存在"
		}
		if err := m.updateStep(record, StepDelete, StepSucceeded, message); err != nil {
			return Result{}, m.operationError(record, "state_write_failed", "服务已注销，但无法更新操作记录", err)
		}
	}

	if stepStatus(record, StepIngress) != StepSucceeded {
		if m.ingress == nil {
			if err := m.updateStep(record, StepIngress, StepSkipped, "控制台未启用 nginx 入口管理"); err != nil {
				return Result{}, m.operationError(record, "state_write_failed", "无法更新入口移除状态", err)
			}
		} else {
			change, ingressErr := m.ingress.Remove(ctx, record.ID)
			if ingressErr != nil {
				return m.failUninstall(
					record,
					StepIngress,
					"移除 nginx 入口失败："+ingressErr.Error(),
					OperationPartial,
					"ingress_remove_failed",
					actor,
					remoteIP,
					ingressErr,
				)
			}
			message := "没有需要移除的 SuperWisdom 站点"
			if change.Changed {
				message = "已移除 nginx 站点并重新加载"
			}
			if err := m.updateStep(record, StepIngress, StepSucceeded, message); err != nil {
				return Result{}, m.operationError(record, "state_write_failed", "入口已移除，但无法更新操作记录", err)
			}
		}
	}

	if stepStatus(record, StepArchive) != StepSucceeded {
		sourceExists, sourceErr := pathIsRegularFile(record.ManifestPath)
		archiveExists, archiveErr := pathIsRegularFile(record.ArchivePath)
		if sourceErr != nil || archiveErr != nil {
			return m.failUninstall(record, StepArchive, "无法检查清单归档状态", OperationNeedsAttention, "needs_attention", actor, remoteIP, errors.Join(sourceErr, archiveErr))
		}
		switch {
		case sourceExists && archiveExists:
			message := "原清单和归档清单同时存在"
			return m.failUninstall(record, StepArchive, message, OperationNeedsAttention, "needs_attention", actor, remoteIP, nil)
		case !sourceExists && !archiveExists:
			message := "原清单和归档清单都不存在"
			return m.failUninstall(record, StepArchive, message, OperationNeedsAttention, "needs_attention", actor, remoteIP, nil)
		case sourceExists:
			if err := m.archiveManifest(record.ManifestPath, record.ArchivePath); err != nil {
				return m.failUninstall(record, StepArchive, err.Error(), OperationPartial, "archive_failed", actor, remoteIP, err)
			}
		}
		if err := m.updateStep(record, StepArchive, StepSucceeded, "清单已归档"); err != nil {
			return Result{}, m.operationError(record, "state_write_failed", "清单已归档，但无法更新操作记录", err)
		}
	}

	record.State = OperationCompleted
	record.Error = ""
	if record.CompletedAt == nil {
		completed := m.now().UTC()
		record.CompletedAt = &completed
	}
	if err := m.saveOperation(record); err != nil {
		return Result{}, m.operationError(record, "state_write_failed", "卸载已完成，但无法更新操作记录", err)
	}
	_ = m.writeUninstallAudit(record, actor, remoteIP, "succeeded", "卸载完成，业务文件未删除并已进入隔离区")
	return resultFromRecord(record, "服务已卸载，项目目录已完整移入隔离区"), nil
}

func (m *Manager) stopForUninstall(ctx context.Context, record *operationRecord, moved bool) error {
	status := m.control.Status(ctx, record.Target)
	if !status.Available {
		if moved && status.Missing {
			return m.updateStep(record, StepStop, StepSkipped, "Windows 服务已不存在")
		}
		message := status.Error
		if message == "" {
			message = "无法查询 Windows 服务状态"
		}
		return errors.New(message)
	}
	switch status.State {
	case "stopped":
		return m.updateStep(record, StepStop, StepSkipped, "服务原本已停止")
	case "running", "paused":
		stopCtx, cancel := context.WithTimeout(ctx, m.actionTimeout)
		result, err := m.control.Execute(stopCtx, record.Target, control.ActionStop, m.actionTimeout)
		cancel()
		if err != nil {
			return fmt.Errorf("停止 Windows 服务失败：%w", err)
		}
		if result.State != "stopped" {
			return fmt.Errorf("Windows 服务未进入停止状态，当前为 %s", result.State)
		}
		return m.updateStep(record, StepStop, StepSucceeded, "Windows 服务已停止")
	default:
		return fmt.Errorf("Windows 服务处于 %s，当前不能安全卸载", status.State)
	}
}

func (m *Manager) rollbackAfterDeleteFailure(
	record *operationRecord,
	cause error,
	actor string,
	remoteIP string,
) (Result, error) {
	rollbackErr := m.rollbackDirectory(record.QuarantinePath, record.Directory)
	if rollbackErr != nil {
		message := fmt.Sprintf("注销 Windows 服务失败，且项目目录自动移回失败：%v", rollbackErr)
		return m.failUninstall(record, StepDelete, message, OperationNeedsAttention, "needs_attention", actor, remoteIP, cause)
	}
	now := m.now().UTC()
	setStep(record, StepDelete, StepFailed, cause.Error(), now)
	setStep(record, StepMove, StepRolledBack, "注销失败，项目目录已移回原位置", now)
	record.Error = cause.Error()

	restoreErr := error(nil)
	if record.OriginallyRunning {
		startCtx, cancel := context.WithTimeout(context.Background(), m.actionTimeout)
		_, restoreErr = m.control.Execute(startCtx, record.Target, control.ActionStart, m.actionTimeout)
		cancel()
	}
	if restoreErr != nil {
		record.State = OperationNeedsAttention
		record.Error = fmt.Sprintf("注销失败，目录已移回，但服务恢复启动失败：%v", restoreErr)
		if err := m.saveOperation(record); err != nil {
			return Result{}, m.operationError(record, "state_write_failed", record.Error, err)
		}
		_ = m.writeUninstallAudit(record, actor, remoteIP, "needs-attention", record.Error)
		return Result{}, m.operationError(record, "needs_attention", record.Error, cause)
	}

	record.State = OperationPartial
	message := "Windows 服务注销失败，项目目录已移回原位置，业务文件未删除"
	if record.OriginallyRunning {
		message += "，服务已尝试恢复启动"
	}
	if err := m.saveOperation(record); err != nil {
		return Result{}, m.operationError(record, "state_write_failed", message, err)
	}
	_ = m.writeUninstallAudit(record, actor, remoteIP, "rolled-back", message)
	return Result{}, m.operationError(record, "uninstall_rolled_back", message, cause)
}

func (m *Manager) failUninstall(
	record *operationRecord,
	step string,
	message string,
	state string,
	code string,
	actor string,
	remoteIP string,
	cause error,
) (Result, error) {
	now := m.now().UTC()
	if step != "" {
		setStep(record, step, StepFailed, message, now)
	}
	record.State = state
	record.Error = message
	if err := m.saveOperation(record); err != nil {
		message += "；同时无法更新操作状态"
		record.Error = message
	}
	_ = m.writeUninstallAudit(record, actor, remoteIP, state, message)
	return Result{}, m.operationError(record, code, message, cause)
}

func (m *Manager) updateStep(record *operationRecord, name, status, message string) error {
	setStep(record, name, status, message, m.now().UTC())
	return m.saveOperation(record)
}

func (m *Manager) moveProjectDirectory(source, destination string) error {
	reparse, err := pathHasReparsePoint(source)
	if err != nil {
		return fmt.Errorf("检查项目目录重解析点失败：%w", err)
	}
	if reparse {
		return errors.New("项目目录或其上级包含重解析点，拒绝移动")
	}
	if !m.sameVolume(source, destination) {
		return errors.New("项目目录与隔离区不在同一磁盘卷")
	}
	destinationExists, err := pathExists(destination)
	if err != nil {
		return fmt.Errorf("检查隔离目标失败：%w", err)
	}
	if destinationExists {
		return errors.New("隔离目标已存在，拒绝覆盖")
	}
	parent := filepath.Dir(destination)
	reparse, err = pathHasReparsePoint(parent)
	if err != nil {
		return fmt.Errorf("检查隔离目录重解析点失败：%w", err)
	}
	if reparse {
		return errors.New("隔离区或其上级包含重解析点，拒绝移动")
	}
	if err := m.prepareSecureDirectory(parent); err != nil {
		return fmt.Errorf("准备隔离目录失败：%w", err)
	}
	reparse, err = pathHasReparsePoint(parent)
	if err != nil {
		return fmt.Errorf("再次检查隔离目录重解析点失败：%w", err)
	}
	if reparse {
		return errors.New("隔离区或其上级包含重解析点，拒绝移动")
	}
	if err := m.movePath(source, destination); err != nil {
		return fmt.Errorf("移动项目目录失败：%w", err)
	}
	if err := m.secureDirectory(destination); err != nil {
		rollbackErr := m.movePath(destination, source)
		if rollbackErr != nil {
			return fmt.Errorf("项目目录已移动，但无法收紧隔离区权限：%v；自动移回失败：%w", err, rollbackErr)
		}
		return fmt.Errorf("无法收紧隔离区权限，项目目录已移回原位置：%w", err)
	}
	return nil
}

func (m *Manager) rollbackDirectory(quarantinePath, originalPath string) error {
	quarantineExists, err := pathIsDirectory(quarantinePath)
	if err != nil {
		return err
	}
	if !quarantineExists {
		originalExists, originalErr := pathIsDirectory(originalPath)
		if originalErr != nil {
			return originalErr
		}
		if originalExists {
			return nil
		}
		return errors.New("隔离目录和原目录都不存在")
	}
	originalExists, err := pathExists(originalPath)
	if err != nil {
		return err
	}
	if originalExists {
		return errors.New("原目录已存在，拒绝覆盖")
	}
	if err := os.MkdirAll(filepath.Dir(originalPath), 0o700); err != nil {
		return fmt.Errorf("恢复原目录上级路径失败：%w", err)
	}
	if err := m.movePath(quarantinePath, originalPath); err != nil {
		return fmt.Errorf("将项目目录移回原位置失败：%w", err)
	}
	return nil
}

func (m *Manager) archiveManifest(source, destination string) error {
	if m.archiveFile != nil {
		return m.archiveFile(source, destination)
	}
	return m.archiveManifestFile(source, destination)
}

func (m *Manager) archiveManifestFile(source, destination string) error {
	if err := m.prepareSecureDirectory(m.retiredDir); err != nil {
		return fmt.Errorf("准备清单归档目录失败：%w", err)
	}
	if err := os.Rename(source, destination); err == nil {
		return nil
	}

	input, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("打开清单失败：%w", err)
	}
	defer input.Close()
	temp, err := os.CreateTemp(m.retiredDir, "."+filepath.Base(destination)+".*.tmp")
	if err != nil {
		return fmt.Errorf("创建清单归档临时文件失败：%w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("设置清单归档权限失败：%w", err)
	}
	if _, err := io.Copy(temp, input); err != nil {
		_ = temp.Close()
		return fmt.Errorf("复制清单失败：%w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("同步清单归档失败：%w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("关闭清单归档失败：%w", err)
	}
	if err := atomicReplace(tempName, destination); err != nil {
		return fmt.Errorf("写入归档清单失败：%w", err)
	}
	if err := os.Remove(source); err != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("删除原清单失败：%w", err)
	}
	return nil
}

func (m *Manager) movePath(source, destination string) error {
	if m.moveDirectory != nil {
		return m.moveDirectory(source, destination)
	}
	return os.Rename(source, destination)
}

func pathExists(path string) (bool, error) {
	if strings.TrimSpace(path) == "" {
		return false, errors.New("路径为空")
	}
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func pathIsDirectory(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

func pathIsRegularFile(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

func resultFromRecord(record *operationRecord, message string) Result {
	return Result{
		ID:             record.ID,
		State:          record.State,
		Message:        message,
		QuarantinePath: record.QuarantinePath,
		Steps:          append([]StepResult(nil), record.Steps...),
	}
}
