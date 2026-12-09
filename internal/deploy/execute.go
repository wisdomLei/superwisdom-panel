package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/ingress"
	"github.com/wisdomLei/superwisdom-panel/internal/manifest"
)

const (
	releaseRetainedDirectory = "_retained"
	failedReleaseDirectory   = "_failed"
	stagingRootDirectory     = ".superwisdom-staging"
	retiredRootDirectory     = ".superwisdom-retired"
)

func (m *Manager) execute(ctx context.Context, id string) {
	record, ok := m.beginExecution(id)
	if !ok {
		return
	}
	if record.Release == nil {
		m.finishExecution(id, StatusFailed, "部署记录缺少发布描述", "")
		return
	}
	release := *record.Release
	auditDetails := map[string]string{
		"jobId":       id,
		"version":     release.Version,
		"sha256":      record.PackageSHA256,
		"installRoot": record.InstallRoot,
		"service":     release.Service.Name,
	}
	m.writeAudit(audit.Event{
		Actor: record.ApprovedBy, Action: "deployment-execute",
		ServiceID: record.ServiceID, ServiceName: record.Name,
		Result: "attempted", Details: auditDetails,
	})

	m.setExecutionStep(id, StepRecord, StepSucceeded, "部署任务已持久化")
	m.setExecutionStep(id, StepValidate, StepRunning, "正在校验发布包和当前服务状态")
	fail := func(step string, err error) {
		m.setExecutionStep(id, step, StepFailed, err.Error())
		m.handleExecutionFailure(ctx, id, step, err)
	}

	packageInfo, err := m.validateExecutionPackage(record, release)
	if err != nil {
		fail(StepValidate, err)
		return
	}
	if err := m.verifyCurrentService(record, release); err != nil {
		fail(StepValidate, err)
		return
	}
	if err := m.checkDeploymentSpace(m.deployRoot, record.InstallRoot, packageInfo, release); err != nil {
		fail(StepValidate, err)
		return
	}
	stagingRoot := filepath.Join(m.deployRoot, stagingRootDirectory)
	if err := m.ensureStagingRoot(stagingRoot); err != nil {
		fail(StepValidate, err)
		return
	}
	if _, err := m.retainStaging(id); err != nil {
		fail(StepValidate, fmt.Errorf("隔离上次中断的暂存目录：%w", err))
		return
	}
	stagingPath := filepath.Join(stagingRoot, id)
	if err := ExtractPackage(record.PackagePath, stagingPath); err != nil {
		fail(StepValidate, fmt.Errorf("解压发布包：%w", err))
		return
	}
	if err := m.validateExtractedApp(stagingPath, release); err != nil {
		fail(StepValidate, err)
		return
	}
	if err := m.ensureLayout(record.InstallRoot); err != nil {
		fail(StepValidate, err)
		return
	}
	if record.FirstInstall {
		if _, ok := m.mutateExecution(id, func(item *jobRecord) {
			item.LayoutCreated = true
		}); !ok {
			return
		}
	}
	m.setExecutionStep(id, StepValidate, StepSucceeded, "发布包、服务快照和磁盘空间校验通过")

	status := m.control.Status(ctx, release.Service.Name)
	originalRunning := !record.FirstInstall && status.State == "running"
	if !record.FirstInstall && (!status.Available || status.Missing) {
		fail(StepStop, errors.New("现有 Windows 服务不可查询，无法安全停止"))
		return
	}
	if _, ok := m.mutateExecution(id, func(item *jobRecord) {
		item.MutationStarted = true
		item.OriginalRunning = originalRunning
	}); !ok {
		return
	}

	m.setExecutionStep(id, StepStop, StepRunning, "正在停止现有服务")
	if !record.FirstInstall && status.State != "stopped" {
		if _, err := m.control.Execute(ctx, release.Service.Name, control.ActionStop, m.serviceTimeout); err != nil {
			fail(StepStop, fmt.Errorf("停止现有服务：%w", err))
			return
		}
		m.setExecutionStep(id, StepStop, StepSucceeded, "现有服务已停止")
	} else if record.FirstInstall {
		m.setExecutionStep(id, StepStop, StepSkipped, "首次安装没有现有服务")
	} else {
		m.setExecutionStep(id, StepStop, StepSkipped, "现有服务原本已停止")
	}
	terminated, err := m.stopAppProcesses(record.InstallRoot, appProcessGrace, appProcessTerminateWait)
	if err != nil {
		fail(StepStop, fmt.Errorf("旧程序进程仍在占用程序目录：%w", err))
		return
	}
	if terminated > 0 {
		m.setExecutionStep(
			id,
			StepStop,
			StepSucceeded,
			fmt.Sprintf("现有服务已停止，并结束了 %d 个残留进程", terminated),
		)
	}

	m.setExecutionStep(id, StepBackup, StepRunning, "正在备份服务和数据")
	configBackup, backupPath, backedUp, err := m.backupBeforeSwitch(record, release)
	if err != nil {
		fail(StepBackup, err)
		return
	}
	m.mutateExecution(id, func(item *jobRecord) {
		item.ServiceConfigBackup = configBackup
		item.BackupPath = backupPath
		item.BackedUpDirectories = copyStringSlice(backedUp)
	})
	if len(backedUp) == 0 && configBackup == "" {
		m.setExecutionStep(id, StepBackup, StepSkipped, "没有需要备份的数据目录或旧服务配置")
	} else {
		m.setExecutionStep(id, StepBackup, StepSucceeded, "升级前数据和服务配置已保留")
	}

	m.setExecutionStep(id, StepSwitch, StepRunning, "正在切换程序目录")
	appBackup, err := m.switchApplication(record, release, stagingPath)
	if err != nil {
		fail(StepSwitch, err)
		return
	}
	if appBackup != "" {
		m.mutateExecution(id, func(item *jobRecord) { item.AppBackupPath = appBackup })
	}
	m.setExecutionStep(id, StepSwitch, StepSucceeded, "新程序目录已激活")

	m.setExecutionStep(id, StepConfigure, StepRunning, "正在创建数据目录和固定 WinSW 配置")
	if err := m.configureService(ctx, record, release); err != nil {
		fail(StepConfigure, err)
		return
	}
	m.setExecutionStep(id, StepConfigure, StepSucceeded, "Windows 服务配置已更新")

	m.setExecutionStep(id, StepStart, StepRunning, "正在启动新版本服务")
	if _, err := m.control.Execute(ctx, release.Service.Name, control.ActionStart, m.serviceTimeout); err != nil {
		fail(StepStart, fmt.Errorf("启动新版本服务：%w", err))
		return
	}
	startStatus := m.control.Status(ctx, release.Service.Name)
	if !startStatus.Available || startStatus.State != "running" {
		fail(StepStart, fmt.Errorf("服务未进入运行状态：%s", firstNonEmpty(startStatus.Error, startStatus.State)))
		return
	}
	m.setExecutionStep(id, StepStart, StepSucceeded, "新版本服务正在运行")

	m.setExecutionStep(id, StepHealth, StepRunning, "正在检查健康端点")
	if err := m.waitForHealth(ctx, release.Health); err != nil {
		fail(StepHealth, fmt.Errorf("健康检查失败：%w", err))
		return
	} else {
		m.setExecutionStep(id, StepHealth, StepSucceeded, "健康端点返回成功")
	}

	m.setExecutionStep(id, StepIngress, StepRunning, "正在配置 HTTPS 入口")
	if err := m.applyIngress(ctx, id, record, release); err != nil {
		fail(StepIngress, err)
		return
	}

	m.setExecutionStep(id, StepManifest, StepRunning, "正在发布服务清单")
	if err := m.publishManifest(record, release); err != nil {
		fail(StepManifest, fmt.Errorf("发布服务清单：%w", err))
		return
	}
	m.setExecutionStep(id, StepManifest, StepSucceeded, "服务清单已发布")
	m.setExecutionStep(id, StepRollback, StepSkipped, "部署成功，没有执行回滚")

	warning := m.pruneRetained(record.InstallRoot, release)
	m.finishExecution(id, StatusSucceeded, "", warning)
	m.writeAudit(audit.Event{
		Actor: record.ApprovedBy, Action: "deployment-execute",
		ServiceID: record.ServiceID, ServiceName: record.Name,
		Result: "succeeded", Details: auditDetails,
	})
	m.notifyChange()
}

func (m *Manager) beginExecution(id string) (jobRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.jobs[id]
	if !ok || record.Status != StatusApproved {
		if m.activeID == id {
			m.activeID = ""
		}
		return jobRecord{}, false
	}
	now := m.now().UTC()
	record.Status = StatusRunning
	record.StartedAt = &now
	record.UpdatedAt = now
	if err := saveJobs(m.jobsPath, m.jobs); err != nil {
		record.Status = StatusFailed
		record.Error = "无法持久化部署开始状态：" + err.Error()
		record.CompletedAt = &now
		m.activeID = ""
		_ = saveJobs(m.jobsPath, m.jobs)
		m.notifyChangeLocked()
		return jobRecord{}, false
	}
	m.notifyChangeLocked()
	copy := *record
	copy.Steps = append([]JobStep(nil), record.Steps...)
	if record.Release != nil {
		release := *record.Release
		copy.Release = &release
	}
	return copy, true
}

func (m *Manager) finishExecution(id, status, message, warning string) {
	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.jobs[id]
	if !ok {
		if m.activeID == id {
			m.activeID = ""
		}
		return
	}
	record.Status = status
	record.CompletedAt = &now
	record.UpdatedAt = now
	record.Error = message
	record.Warning = warning
	if m.activeID == id {
		m.activeID = ""
	}
	_ = saveJobs(m.jobsPath, m.jobs)
	m.notifyChangeLocked()
}

func (m *Manager) setExecutionStep(id, name, status, message string) {
	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.jobs[id]
	if !ok {
		return
	}
	for index := range record.Steps {
		if record.Steps[index].Name != name {
			continue
		}
		record.Steps[index].Status = status
		record.Steps[index].Message = message
		record.Steps[index].At = &now
		break
	}
	record.UpdatedAt = now
	_ = saveJobs(m.jobsPath, m.jobs)
	m.notifyChangeLocked()
}

func (m *Manager) mutateExecution(id string, update func(*jobRecord)) (jobRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.jobs[id]
	if !ok {
		return jobRecord{}, false
	}
	update(record)
	record.UpdatedAt = m.now().UTC()
	_ = saveJobs(m.jobsPath, m.jobs)
	m.notifyChangeLocked()
	copy := *record
	copy.Steps = append([]JobStep(nil), record.Steps...)
	if record.Release != nil {
		release := *record.Release
		copy.Release = &release
	}
	return copy, true
}

func (m *Manager) validateExecutionPackage(record jobRecord, release Release) (PackageInfo, error) {
	if !pathWithin(record.PackagePath, m.inboxDir) {
		return PackageInfo{}, errors.New("发布包不在受控 inbox 中")
	}
	info, err := ValidatePackageFile(record.PackagePath, m.packageMaxBytes)
	if err != nil {
		return PackageInfo{}, fmt.Errorf("重新校验发布包：%w", err)
	}
	if !hashMatches(info.Hash, record.PackageSHA256) {
		return PackageInfo{}, errors.New("发布包哈希在批准后发生变化，拒绝部署")
	}
	if !strings.EqualFold(info.Release.ID, release.ID) ||
		info.Release.Version != release.Version ||
		!strings.EqualFold(info.Release.Service.Name, release.Service.Name) {
		return PackageInfo{}, errors.New("发布包内容与待部署记录不一致")
	}
	return info, nil
}

func (m *Manager) verifyCurrentService(record jobRecord, release Release) error {
	firstInstall, previousVersion, previousTarget, previousDirectory, _, err :=
		m.inspectCurrentService(release)
	if err != nil {
		return err
	}
	if firstInstall != record.FirstInstall ||
		previousVersion != record.PreviousVersion ||
		!strings.EqualFold(previousTarget, record.PreviousTarget) ||
		!samePath(previousDirectory, record.PreviousDirectory) {
		return errors.New("服务快照在批准后发生变化，请重新上传发布包")
	}
	expectedRoot := filepath.Join(m.deployRoot, release.ID)
	if !samePath(record.InstallRoot, expectedRoot) {
		return errors.New("部署安装目录与任务记录不一致")
	}
	if reparse, err := pathHasReparsePoint(expectedRoot); err != nil {
		return fmt.Errorf("检查安装目录重解析点：%w", err)
	} else if reparse {
		return errors.New("部署安装目录不能是符号链接、junction 或其他重解析点")
	}
	return nil
}

func (m *Manager) ensureLayout(root string) error {
	for _, name := range []string{"app", "releases", "data", "config", "logs", "service", "backups"} {
		path := filepath.Join(root, name)
		if reparse, err := pathHasReparsePoint(path); err != nil {
			return fmt.Errorf("检查 %s：%w", name, err)
		} else if reparse {
			return fmt.Errorf("%s 目录不能是重解析点", name)
		}
		if err := os.MkdirAll(path, 0o750); err != nil {
			return fmt.Errorf("创建 %s 目录：%w", name, err)
		}
	}
	return nil
}

func (m *Manager) ensureStagingRoot(root string) error {
	if reparse, err := pathHasReparsePoint(root); err != nil {
		return fmt.Errorf("检查部署暂存根目录：%w", err)
	} else if reparse {
		return errors.New("部署暂存根目录不能是重解析点")
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return fmt.Errorf("创建部署暂存根目录：%w", err)
	}
	return nil
}

func (m *Manager) retainStaging(jobID string) (string, error) {
	stagingRoot := filepath.Join(m.deployRoot, stagingRootDirectory)
	source := filepath.Join(stagingRoot, jobID)
	if _, err := os.Lstat(source); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	if reparse, err := pathHasReparsePoint(source); err != nil {
		return "", err
	} else if reparse {
		return "", errors.New("暂存目录不能是重解析点")
	}
	retainedRoot := filepath.Join(stagingRoot, releaseRetainedDirectory)
	if err := os.MkdirAll(retainedRoot, 0o750); err != nil {
		return "", err
	}
	destination := filepath.Join(
		retainedRoot,
		jobID+"-"+m.now().UTC().Format("20060102T150405.000000000Z"),
	)
	if err := moveUnique(m.movePath, source, destination); err != nil {
		return "", err
	}
	return destination, nil
}

func (m *Manager) quarantineFirstInstallLayout(id string, record jobRecord) (string, error) {
	root := filepath.Clean(record.InstallRoot)
	if !pathWithin(root, m.deployRoot) {
		return "", errors.New("首次安装目录不在部署根目录内")
	}
	if reparse, err := pathHasReparsePoint(root); err != nil {
		return "", err
	} else if reparse {
		return "", errors.New("首次安装目录包含重解析点")
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	serviceName := firstNonEmpty(record.TargetService)
	if serviceName == "" && record.Release != nil {
		serviceName = record.Release.Service.Name
	}
	if serviceName != "" {
		status := m.control.Status(context.Background(), serviceName)
		if !status.Missing {
			return "", fmt.Errorf("无法确认首次安装的服务已注销：%s", firstNonEmpty(status.Error, status.State))
		}
	}
	retiredRoot := filepath.Join(m.deployRoot, retiredRootDirectory)
	if err := os.MkdirAll(retiredRoot, 0o750); err != nil {
		return "", err
	}
	destination := filepath.Join(
		retiredRoot,
		id+"-"+m.now().UTC().Format("20060102T150405.000000000Z"),
	)
	if err := moveUniqueWithRetry(m.movePath, root, destination); err != nil {
		return "", err
	}
	return destination, nil
}

func (m *Manager) checkDeploymentSpace(
	diskRoot, installRoot string,
	info PackageInfo,
	release Release,
) error {
	available, err := m.availableDisk(diskRoot)
	if err != nil {
		return fmt.Errorf("读取部署磁盘空间：%w", err)
	}
	required := uint64(0)
	if info.Uncompressed > 0 {
		required += uint64(info.Uncompressed)
	}
	if release.Backup.Mode == "copy" {
		for _, directory := range release.Data.Directories {
			size, err := directorySize(filepath.Join(installRoot, "data", filepath.FromSlash(directory)))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("计算数据目录空间：%w", err)
			}
			required += uint64(size)
		}
	}
	const reserve = 64 << 20
	if required > ^uint64(0)-reserve {
		return errors.New("部署所需磁盘空间计算溢出")
	}
	required += reserve
	if available < required {
		return fmt.Errorf("磁盘空间不足：需要至少 %s，可用 %s", formatBytes(int64(required)), formatBytes(int64(available)))
	}
	return nil
}

func (m *Manager) validateExtractedApp(appPath string, release Release) error {
	entrypoint := filepath.Join(appPath, filepath.FromSlash(cleanRelative(release.Service.Entrypoint)))
	if !pathWithin(entrypoint, appPath) {
		return errors.New("服务入口超出程序目录")
	}
	info, err := os.Stat(entrypoint)
	if err != nil {
		return fmt.Errorf("服务入口不可用：%w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("服务入口不是普通文件")
	}
	if reparse, err := pathHasReparsePoint(entrypoint); err != nil {
		return fmt.Errorf("检查服务入口：%w", err)
	} else if reparse {
		return errors.New("服务入口不能是符号链接或重解析点")
	}
	working := filepath.Join(appPath, filepath.FromSlash(cleanRelative(release.Service.WorkingDirectory)))
	if !pathWithinOrEqual(working, appPath) {
		return errors.New("服务工作目录超出程序目录")
	}
	if err := os.MkdirAll(working, 0o750); err != nil {
		return fmt.Errorf("创建工作目录：%w", err)
	}
	return nil
}

func (m *Manager) backupBeforeSwitch(record jobRecord, release Release) (
	configBackup, backupPath string,
	directories []string,
	err error,
) {
	if !record.FirstInstall {
		source := filepath.Join(record.InstallRoot, "service", release.Service.Name+".xml")
		if _, statErr := os.Stat(source); statErr == nil {
			destination := filepath.Join(record.InstallRoot, "config", "service-backup-"+record.ID+".xml")
			if copyErr := copyFile(source, destination); copyErr != nil {
				return "", "", nil, fmt.Errorf("备份 Windows 服务配置：%w", copyErr)
			}
			configBackup = destination
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return "", "", nil, fmt.Errorf("检查 Windows 服务配置：%w", statErr)
		}
	}
	if release.Backup.Mode != "copy" || len(release.Data.Directories) == 0 {
		return configBackup, "", nil, nil
	}
	backupName := m.now().UTC().Format("20060102T150405.000000000Z") + "-" + record.ID
	backupPath = filepath.Join(record.InstallRoot, "backups", backupName)
	if err := os.MkdirAll(backupPath, 0o750); err != nil {
		return configBackup, "", nil, fmt.Errorf("创建数据备份目录：%w", err)
	}
	for _, declared := range release.Data.Directories {
		source := filepath.Join(record.InstallRoot, "data", filepath.FromSlash(cleanRelative(declared)))
		info, statErr := os.Stat(source)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return configBackup, backupPath, directories, fmt.Errorf("检查数据目录 %s：%w", declared, statErr)
		}
		if !info.IsDir() {
			return configBackup, backupPath, directories, fmt.Errorf("声明的数据路径 %s 不是目录", declared)
		}
		if reparse, checkErr := pathHasReparsePoint(source); checkErr != nil {
			return configBackup, backupPath, directories, checkErr
		} else if reparse {
			return configBackup, backupPath, directories, fmt.Errorf("数据目录 %s 包含重解析点，拒绝备份", declared)
		}
		destination := filepath.Join(backupPath, "data", filepath.FromSlash(cleanRelative(declared)))
		if err := copyDirectory(source, destination); err != nil {
			return configBackup, backupPath, directories, fmt.Errorf("备份数据目录 %s：%w", declared, err)
		}
		directories = append(directories, cleanRelative(declared))
	}
	return configBackup, backupPath, directories, nil
}

func (m *Manager) switchApplication(record jobRecord, release Release, stagingPath string) (string, error) {
	appPath := filepath.Join(record.InstallRoot, "app")
	appBackup := ""
	if info, err := os.Stat(appPath); err == nil {
		if !info.IsDir() {
			return "", errors.New("现有 app 路径不是目录")
		}
		appBackup = filepath.Join(
			record.InstallRoot,
			"releases",
			m.now().UTC().Format("20060102T150405.000000000Z")+"-"+safeVersionName(record.PreviousVersion),
		)
		if err := m.moveDirectory(appPath, appBackup); err != nil {
			return "", fmt.Errorf("把旧程序移入 releases：%w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("检查现有程序目录：%w", err)
	}
	if err := m.moveDirectory(stagingPath, appPath); err != nil {
		if appBackup != "" {
			_ = m.moveDirectory(appBackup, appPath)
		}
		return "", fmt.Errorf("激活新程序目录：%w", err)
	}
	return appBackup, nil
}

const (
	moveRetryAttempts = 20

	// appProcessGrace lets a stopped service's children exit by themselves
	// before they are terminated, and appProcessTerminateWait is how long the
	// deploy waits for the termination to take effect.
	appProcessGrace         = 10 * time.Second
	appProcessTerminateWait = 10 * time.Second
)

// moveDirectory renames a directory, retrying while Windows still holds an
// open handle inside it. A service stop only guarantees the SCM state; child
// processes (for example a core process spawned by the app) may release their
// handles a few seconds later. Windows reports that race as "Access is denied".
func (m *Manager) moveDirectory(source, destination string) error {
	var last error
	for attempt := 0; attempt < moveRetryAttempts; attempt++ {
		if err := m.movePath(source, destination); err == nil {
			return nil
		} else {
			last = err
		}
		if errors.Is(last, fs.ErrNotExist) || errors.Is(last, fs.ErrExist) {
			return last
		}
		if attempt == moveRetryAttempts-1 {
			break
		}
		delay := m.moveRetryDelay
		if delay <= 0 {
			delay = 500 * time.Millisecond
		}
		time.Sleep(delay)
	}
	return fmt.Errorf("目录仍被占用（已重试 %d 次）：%w", moveRetryAttempts, last)
}

func (m *Manager) configureService(ctx context.Context, record jobRecord, release Release) error {
	appPath := filepath.Join(record.InstallRoot, "app")
	for _, declared := range release.Data.Directories {
		relative := cleanRelative(declared)
		target := filepath.Join(record.InstallRoot, "data", filepath.FromSlash(relative))
		if err := os.MkdirAll(target, 0o750); err != nil {
			return fmt.Errorf("创建数据目录 %s：%w", declared, err)
		}
		link := filepath.Join(appPath, filepath.FromSlash(relative))
		if !pathWithin(link, appPath) {
			return fmt.Errorf("数据目录 %s 超出程序目录", declared)
		}
		if info, err := os.Lstat(link); err == nil {
			if !info.IsDir() || entryIsReparsePoint(link) {
				return fmt.Errorf("程序目录中的 %s 已存在且不是普通目录", declared)
			}
			entries, err := os.ReadDir(link)
			if err != nil {
				return err
			}
			if len(entries) != 0 {
				return fmt.Errorf("程序目录中的 %s 不为空，不能连接持久数据目录", declared)
			}
			if err := os.Remove(link); err != nil {
				return fmt.Errorf("移除空的数据占位目录 %s：%w", declared, err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("检查数据占位目录 %s：%w", declared, err)
		}
		if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
			return fmt.Errorf("创建数据目录父目录 %s：%w", declared, err)
		}
		if err := createDirectoryLink(target, link); err != nil {
			return fmt.Errorf("连接持久数据目录 %s：%w", declared, err)
		}
	}

	serviceDir := filepath.Join(record.InstallRoot, "service")
	configPath := filepath.Join(serviceDir, release.Service.Name+".xml")
	executablePath := filepath.Join(serviceDir, release.Service.Name+".exe")
	config, err := buildWinSWConfig(record, release)
	if err != nil {
		return err
	}
	if err := copyFile(m.winswExe, executablePath); err != nil {
		return fmt.Errorf("安装固定 WinSW：%w", err)
	}
	if err := writeFileAtomic(configPath, config, 0o600); err != nil {
		return fmt.Errorf("写入 WinSW 配置：%w", err)
	}
	if !record.FirstInstall {
		status := m.control.Status(ctx, release.Service.Name)
		if status.Available && !status.Missing {
			commandCtx, cancel := context.WithTimeout(ctx, m.serviceTimeout)
			_, uninstallErr := m.runCommand(commandCtx, executablePath, serviceDir, "uninstall")
			cancel()
			if uninstallErr != nil {
				after := m.control.Status(ctx, release.Service.Name)
				if !after.Missing {
					return fmt.Errorf("WinSW uninstall：%w", uninstallErr)
				}
			}
		} else if !status.Missing {
			return fmt.Errorf("无法确认现有 Windows 服务状态：%s", firstNonEmpty(status.Error, status.State))
		}
	}
	commandCtx, cancel := context.WithTimeout(ctx, m.serviceTimeout)
	defer cancel()
	if _, err := m.runCommand(commandCtx, executablePath, serviceDir, "install"); err != nil {
		return fmt.Errorf("WinSW install：%w", err)
	}
	return nil
}

func buildWinSWConfig(record jobRecord, release Release) ([]byte, error) {
	entrypoint := windowsRelative(release.Service.Entrypoint)
	working := windowsRelative(release.Service.WorkingDirectory)
	appRoot := `%BASE%\..\app`
	executable := appRoot + `\` + entrypoint
	workingDirectory := appRoot
	if working != "" && working != "." {
		workingDirectory += `\` + working
	}
	service := winSWService{
		ID:               release.Service.Name,
		Name:             release.Name,
		Description:      firstNonEmpty(release.Description, release.Name),
		Executable:       executable,
		WorkingDirectory: workingDirectory,
		Environment:      winSWEnvironmentWithSuperWisdomLogs(release.Service.Environment),
		Arguments:        release.Service.Arguments,
		LogPath:          `%BASE%\..\logs`,
		StopTimeout:      fmt.Sprintf("%d sec", maxInt(5, StartTimeoutSeconds(release))),
		StartMode:        "Automatic",
		ServiceAccount:   &winSWServiceAccount{Username: "LocalSystem"},
		Log: winSWLog{
			Mode:          "roll-by-size",
			SizeThreshold: 10240,
			KeepFiles:     8,
		},
		OnFailure: []winSWFailure{{Action: "restart", Delay: "10 sec"}},
	}
	data, err := xml.MarshalIndent(service, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("编码 WinSW 配置：%w", err)
	}
	return append([]byte(xml.Header), append(data, '\n')...), nil
}

func windowsRelative(raw string) string {
	return strings.ReplaceAll(cleanRelative(raw), "/", `\`)
}

type winSWService struct {
	XMLName          xml.Name             `xml:"service"`
	ID               string               `xml:"id"`
	Name             string               `xml:"name"`
	Description      string               `xml:"description,omitempty"`
	Executable       string               `xml:"executable"`
	WorkingDirectory string               `xml:"workingdirectory"`
	Environment      []winSWEnvironment   `xml:"env,omitempty"`
	Arguments        []string             `xml:"argument"`
	LogPath          string               `xml:"logpath"`
	StopTimeout      string               `xml:"stoptimeout"`
	StartMode        string               `xml:"startmode"`
	ServiceAccount   *winSWServiceAccount `xml:"serviceaccount,omitempty"`
	Log              winSWLog             `xml:"log"`
	OnFailure        []winSWFailure       `xml:"onfailure"`
}

type winSWEnvironment struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type winSWServiceAccount struct {
	Username string `xml:"username"`
}

type winSWLog struct {
	Mode          string `xml:"mode,attr"`
	SizeThreshold int    `xml:"sizeThreshold"`
	KeepFiles     int    `xml:"keepFiles"`
}

type winSWFailure struct {
	Action string `xml:"action,attr"`
	Delay  string `xml:"delay,attr"`
}

func sortedWinSWEnvironment(values map[string]string) []winSWEnvironment {
	if len(values) == 0 {
		return nil
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	environment := make([]winSWEnvironment, 0, len(names))
	for _, name := range names {
		environment = append(environment, winSWEnvironment{Name: name, Value: values[name]})
	}
	return environment
}

func winSWEnvironmentWithSuperWisdomLogs(values map[string]string) []winSWEnvironment {
	environment := make(map[string]string, len(values)+1)
	for name, value := range values {
		if strings.EqualFold(name, reservedLogEnvironment) {
			continue
		}
		environment[name] = value
	}
	environment[reservedLogEnvironment] = `%BASE%\..\logs`
	return sortedWinSWEnvironment(environment)
}

func (m *Manager) publishManifest(record jobRecord, release Release) error {
	item := manifest.Manifest{
		SchemaVersion: manifest.SchemaVersionV1,
		ID:            release.ID,
		Name:          release.Name,
		Description:   release.Description,
		Homepage:      release.Homepage,
		Icon:          release.Icon,
		Tags:          append([]string(nil), release.Tags...),
		Version:       release.Version,
		Health:        release.Health,
		Control: manifest.Control{
			Type:    "windows-service",
			Target:  release.Service.Name,
			Actions: []string{"start", "stop", "restart"},
		},
		Runtime: manifest.Runtime{
			Port:                ingressPort(release.Ingress),
			StartTimeoutSeconds: release.Service.StartTimeoutSeconds,
		},
		Management: &manifest.Management{
			Directory: record.InstallRoot,
			Logs:      &manifest.LogsPolicy{Directory: "logs"},
			Uninstall: &manifest.UninstallPolicy{Mode: "quarantine"},
		},
	}
	if item.Homepage == "" && release.Ingress != nil {
		item.Homepage = "https://" + release.Ingress.Host
	}
	item.Normalize()
	if err := item.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(m.servicesDir, 0o750); err != nil {
		return err
	}
	destination := filepath.Join(m.servicesDir, release.ID+".json")
	write := m.writeManifest
	if write == nil {
		write = writeManifestAtomic
	}
	if err := write(destination, data, record.FirstInstall); err != nil {
		return err
	}
	return nil
}

// applyIngress installs the nginx site after the new service is healthy and
// persists the previous state so a later rollback can restore it.
func (m *Manager) applyIngress(ctx context.Context, id string, record jobRecord, release Release) error {
	snippet := ingressConfig(m.ingress, release)
	if snippet != "" {
		path := filepath.Join(record.InstallRoot, "config", "ingress.nginx.conf")
		if err := writeFileAtomic(path, []byte(snippet), 0o600); err != nil {
			return fmt.Errorf("写入入口配置副本：%w", err)
		}
	}
	if m.ingress == nil {
		if release.Ingress != nil {
			return errors.New("发布包声明了 ingress，但控制台未配置 nginx 入口参数，无法创建 HTTPS 入口")
		}
		m.setExecutionStep(id, StepIngress, StepSkipped, "发布包未声明 ingress，控制台也未启用入口管理")
		return nil
	}

	var (
		change ingress.Change
		err    error
	)
	if release.Ingress == nil {
		change, err = m.ingress.Remove(ctx, release.ID)
		if err != nil {
			return fmt.Errorf("移除旧的 nginx 入口：%w", err)
		}
	} else {
		change, err = m.ingress.Apply(ctx, ingress.Site{
			ServiceID: release.ID,
			Host:      release.Ingress.Host,
			Upstream:  release.Ingress.Upstream,
		})
		if err != nil {
			return fmt.Errorf("写入 nginx 入口：%w", err)
		}
	}
	if _, ok := m.mutateExecution(id, func(item *jobRecord) {
		snapshot := change
		item.IngressChange = &snapshot
	}); !ok {
		restoreErr := m.ingress.Restore(ctx, change)
		if restoreErr != nil {
			return fmt.Errorf("部署任务已不存在，且入口变更无法回滚：%w", restoreErr)
		}
		return errors.New("部署任务已不存在，入口变更已撤销")
	}

	switch {
	case release.Ingress != nil && change.Changed:
		m.setExecutionStep(id, StepIngress, StepSucceeded,
			fmt.Sprintf("已配置 https://%s 并重新加载 nginx", release.Ingress.Host))
	case release.Ingress != nil:
		m.setExecutionStep(id, StepIngress, StepSucceeded,
			fmt.Sprintf("https://%s 的入口配置无变化", release.Ingress.Host))
	case change.Changed:
		m.setExecutionStep(id, StepIngress, StepSkipped, "已移除旧的 SuperWisdom 站点并重新加载 nginx")
	default:
		m.setExecutionStep(id, StepIngress, StepSkipped, "发布包未声明 ingress，没有需要移除的 SuperWisdom 站点")
	}
	return nil
}

func (m *Manager) waitForHealth(ctx context.Context, target string) error {
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("健康地址格式不正确")
	}
	deadline := m.now().Add(m.healthTimeout)
	if m.healthDelay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.healthDelay):
		}
	}
	var last error
	for {
		checkCtx, cancel := context.WithTimeout(ctx, minDuration(3*time.Second, time.Until(deadline)))
		request, err := http.NewRequestWithContext(checkCtx, http.MethodGet, target, nil)
		if err == nil {
			request.Header.Set("User-Agent", "SuperWisdom-Panel-Deployment/1")
			response, requestErr := m.httpClient.Do(request)
			if requestErr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
				_ = response.Body.Close()
				if response.StatusCode >= 200 && response.StatusCode < 400 {
					cancel()
					return nil
				}
				last = fmt.Errorf("HTTP %d", response.StatusCode)
			} else {
				last = requestErr
			}
		} else {
			last = err
		}
		cancel()
		if time.Now().Add(500 * time.Millisecond).After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	if last == nil {
		last = errors.New("健康端点未返回成功")
	}
	return last
}

func (m *Manager) handleExecutionFailure(ctx context.Context, id, failedStep string, cause error) {
	record, ok := m.mutateExecution(id, func(item *jobRecord) {})
	if !ok {
		return
	}
	_, stagingErr := m.retainStaging(id)
	stagingWarning := ""
	if stagingErr != nil {
		stagingWarning = "未完成的暂存目录未能移入保留区：" + stagingErr.Error()
	}
	if !record.MutationStarted {
		if record.FirstInstall && (record.LayoutCreated || installLayoutExists(record.InstallRoot)) {
			if _, err := m.quarantineFirstInstallLayout(id, record); err != nil {
				m.finishExecution(
					id,
					StatusNeedsAttention,
					fmt.Sprintf("%s：%s；隔离首次安装目录失败：%s", failedStep, cause, err),
					"首次安装尚未开始变更服务，但安装目录无法安全移入隔离区，请先人工核对。",
				)
				m.writeAudit(audit.Event{
					Actor: record.ApprovedBy, Action: "deployment-execute",
					ServiceID: record.ServiceID, ServiceName: record.Name,
					Result:  "failed",
					Message: fmt.Sprintf("%s；隔离首次安装目录失败：%s", cause, err),
					Details: map[string]string{
						"jobId": id, "step": failedStep, "installRoot": record.InstallRoot,
					},
				})
				return
			}
			m.clearPreMutationState(id)
		}
		warning := stagingWarning
		m.finishExecution(id, StatusFailed, fmt.Sprintf("%s：%s", failedStep, cause), warning)
		m.writeAudit(audit.Event{
			Actor: record.ApprovedBy, Action: "deployment-execute",
			ServiceID: record.ServiceID, ServiceName: record.Name,
			Result: "failed", Message: cause.Error(),
			Details: map[string]string{"jobId": id, "step": failedStep},
		})
		m.notifyChange()
		return
	}

	m.setExecutionStep(id, StepRollback, StepRunning, "正在恢复部署前的程序、数据和服务")
	rollbackErr := m.rollback(ctx, record, record.Release)
	message := fmt.Sprintf("%s：%s", failedStep, cause)
	if rollbackErr != nil {
		m.setExecutionStep(id, StepRollback, StepFailed, rollbackErr.Error())
		message += "；回滚未完成：" + rollbackErr.Error()
		m.finishExecution(id, StatusNeedsAttention, message,
			"部分变更可能仍然生效，请按步骤核对服务、程序和目录状态后再继续")
	} else {
		m.setExecutionStep(id, StepRollback, StepRolledBack, "已恢复部署前的程序、数据和服务")
		warning := "部署失败，已回滚到部署前状态"
		if record.FirstInstall {
			if _, quarantineErr := m.quarantineFirstInstallLayout(id, record); quarantineErr != nil {
				m.setExecutionStep(id, StepRollback, StepFailed, quarantineErr.Error())
				m.finishExecution(
					id,
					StatusNeedsAttention,
					message+"；隔离首次安装目录失败："+quarantineErr.Error(),
					"服务已回滚，但未完成的首次安装目录无法移入隔离区，请先人工核对。",
				)
				m.writeAudit(audit.Event{
					Actor: record.ApprovedBy, Action: "deployment-execute",
					ServiceID: record.ServiceID, ServiceName: record.Name,
					Result: "failed", Message: message + "；隔离首次安装目录失败：" + quarantineErr.Error(),
					Details: map[string]string{"jobId": id, "step": failedStep, "rollback": "true"},
				})
				return
			}
			m.clearPreMutationState(id)
			warning = "部署失败，已回滚到部署前状态；未完成的首次安装目录已移入隔离区，可重新批准同一发布包"
		}
		if stagingWarning != "" {
			warning += "；" + stagingWarning
		}
		m.finishExecution(id, StatusFailed, message, warning)
	}
	m.writeAudit(audit.Event{
		Actor: record.ApprovedBy, Action: "deployment-execute",
		ServiceID: record.ServiceID, ServiceName: record.Name,
		Result: "failed", Message: message,
		Details: map[string]string{
			"jobId": id, "step": failedStep, "rollback": fmt.Sprint(rollbackErr == nil),
			"installRoot": record.InstallRoot, "service": record.TargetService,
		},
	})
	m.notifyChange()
}

func (m *Manager) clearPreMutationState(id string) {
	m.mutateExecution(id, func(item *jobRecord) {
		item.MutationStarted = false
		item.LayoutCreated = false
		item.OriginalRunning = false
		item.AppBackupPath = ""
		item.ServiceConfigBackup = ""
		item.BackupPath = ""
		item.BackedUpDirectories = nil
		item.IngressChange = nil
	})
}

func installLayoutExists(root string) bool {
	nonEmpty, err := directoryNonEmpty(root)
	if err == nil {
		return nonEmpty
	}
	_, statErr := os.Lstat(root)
	return statErr == nil
}

func (m *Manager) rollback(ctx context.Context, record jobRecord, release *Release) error {
	if release == nil {
		return errors.New("部署记录缺少发布描述")
	}
	var problems []string
	appendProblem := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	status := m.control.Status(ctx, release.Service.Name)
	if status.Available && !status.Missing && status.State != "stopped" {
		if _, err := m.control.Execute(ctx, release.Service.Name, control.ActionStop, m.serviceTimeout); err != nil {
			appendProblem("停止失败版本服务：%v", err)
		}
	}

	appPath := filepath.Join(record.InstallRoot, "app")
	if record.AppBackupPath != "" {
		if _, err := os.Stat(record.AppBackupPath); err == nil {
			if _, err := os.Stat(appPath); err == nil {
				failedPath := filepath.Join(record.InstallRoot, "releases", failedReleaseDirectory+"-"+record.ID+"-app")
				if err := moveUnique(m.movePath, appPath, failedPath); err != nil {
					appendProblem("保留失败程序目录：%v", err)
				}
			}
			if err := m.movePath(record.AppBackupPath, appPath); err != nil {
				appendProblem("恢复旧程序目录：%v", err)
			}
		} else {
			appendProblem("旧程序目录不存在：%v", err)
		}
	} else if record.FirstInstall {
		if _, err := os.Stat(appPath); err == nil {
			failedPath := filepath.Join(record.InstallRoot, "releases", failedReleaseDirectory+"-"+record.ID+"-app")
			if err := moveUnique(m.movePath, appPath, failedPath); err != nil {
				appendProblem("保留失败安装程序目录：%v", err)
			}
		}
	}

	if record.BackedUpDirectories != nil && record.BackupPath != "" {
		if err := m.restoreData(record); err != nil {
			appendProblem("恢复数据目录：%v", err)
		}
	}

	if record.ServiceConfigBackup != "" {
		target := filepath.Join(record.InstallRoot, "service", release.Service.Name+".xml")
		if err := copyFile(record.ServiceConfigBackup, target); err != nil {
			appendProblem("恢复旧 WinSW 配置：%v", err)
		} else if err := m.reinstallService(ctx, record.InstallRoot, release.Service.Name); err != nil {
			appendProblem("重新安装旧 Windows 服务：%v", err)
		}
	}

	if record.FirstInstall {
		exe := filepath.Join(record.InstallRoot, "service", release.Service.Name+".exe")
		if _, err := os.Stat(exe); err == nil {
			commandCtx, cancel := context.WithTimeout(ctx, m.serviceTimeout)
			_, commandErr := m.runCommand(commandCtx, exe, filepath.Dir(exe), "uninstall")
			cancel()
			after := m.control.Status(ctx, release.Service.Name)
			if commandErr != nil && !after.Missing {
				appendProblem("移除首次安装的 Windows 服务：%v", commandErr)
			}
		}
	} else if record.OriginalRunning {
		if _, err := m.control.Execute(ctx, release.Service.Name, control.ActionStart, m.serviceTimeout); err != nil {
			appendProblem("启动旧版本服务：%v", err)
		} else if record.PreviousHealth != "" {
			if err := m.waitForHealth(ctx, record.PreviousHealth); err != nil {
				appendProblem("旧版本健康检查：%v", err)
			}
		}
	}

	if record.IngressChange != nil && record.IngressChange.Changed && m.ingress != nil {
		if err := m.ingress.Restore(ctx, *record.IngressChange); err != nil {
			appendProblem("恢复 nginx 入口：%v", err)
		}
	}

	if len(problems) != 0 {
		return errors.New(strings.Join(problems, "；"))
	}
	return nil
}

func (m *Manager) restoreData(record jobRecord) error {
	var problems []string
	for _, declared := range record.BackedUpDirectories {
		backup := filepath.Join(record.BackupPath, "data", filepath.FromSlash(cleanRelative(declared)))
		target := filepath.Join(record.InstallRoot, "data", filepath.FromSlash(cleanRelative(declared)))
		if _, err := os.Stat(backup); err != nil {
			problems = append(problems, fmt.Sprintf("%s 的备份不存在：%v", declared, err))
			continue
		}
		if _, err := os.Stat(target); err == nil {
			quarantineRoot := filepath.Join(record.InstallRoot, "backups", record.ID+"-rollback-current")
			quarantine := filepath.Join(
				quarantineRoot,
				filepath.FromSlash(cleanRelative(declared)),
			)
			if err := os.MkdirAll(filepath.Dir(quarantine), 0o750); err != nil {
				problems = append(problems, fmt.Sprintf("创建回滚数据隔离目录 %s：%v", declared, err))
				continue
			}
			if err := moveUnique(m.movePath, target, quarantine); err != nil {
				problems = append(problems, fmt.Sprintf("保留当前 %s 数据：%v", declared, err))
				continue
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			problems = append(problems, fmt.Sprintf("检查当前 %s 数据：%v", declared, err))
			continue
		}
		if err := copyDirectory(backup, target); err != nil {
			problems = append(problems, fmt.Sprintf("恢复 %s 数据：%v", declared, err))
		}
	}
	if len(problems) != 0 {
		return errors.New(strings.Join(problems, "；"))
	}
	return nil
}

func (m *Manager) reinstallService(ctx context.Context, installRoot, serviceName string) error {
	exe := filepath.Join(installRoot, "service", serviceName+".exe")
	if _, err := os.Stat(exe); err != nil {
		return fmt.Errorf("检查 WinSW 可执行文件：%w", err)
	}
	status := m.control.Status(ctx, serviceName)
	if status.Available && !status.Missing {
		commandCtx, cancel := context.WithTimeout(ctx, m.serviceTimeout)
		_, uninstallErr := m.runCommand(commandCtx, exe, filepath.Dir(exe), "uninstall")
		cancel()
		if uninstallErr != nil {
			after := m.control.Status(ctx, serviceName)
			if !after.Missing {
				return fmt.Errorf("卸载当前服务：%w", uninstallErr)
			}
		}
	} else if !status.Missing {
		return fmt.Errorf("无法确认服务状态：%s", firstNonEmpty(status.Error, status.State))
	}
	commandCtx, cancel := context.WithTimeout(ctx, m.serviceTimeout)
	defer cancel()
	if _, err := m.runCommand(commandCtx, exe, filepath.Dir(exe), "install"); err != nil {
		return fmt.Errorf("安装服务：%w", err)
	}
	return nil
}

func (m *Manager) pruneRetained(root string, release Release) string {
	var warnings []string
	oldReleases := m.releaseRetention - 1
	if oldReleases < 0 {
		oldReleases = 0
	}
	if err := retainNewest(m.moveDirectory, filepath.Join(root, "releases"), oldReleases); err != nil {
		warnings = append(warnings, "旧程序版本归档失败（不影响本次部署）："+err.Error())
	}
	keep := BackupKeep(release)
	if release.Backup.Mode == "copy" && keep > 0 {
		if err := retainNewest(m.moveDirectory, filepath.Join(root, "backups"), keep); err != nil {
			warnings = append(warnings, "旧数据备份归档失败（不影响本次部署）："+err.Error())
		}
	}
	return strings.Join(warnings, "；")
}

func retainNewest(move func(string, string) error, root string, keep int) error {
	if keep < 0 {
		keep = 0
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	type candidate struct {
		name string
		mod  time.Time
	}
	var directories []candidate
	for _, entry := range entries {
		if !entry.IsDir() ||
			strings.EqualFold(entry.Name(), releaseRetainedDirectory) ||
			strings.HasPrefix(entry.Name(), ".") ||
			strings.HasPrefix(entry.Name(), failedReleaseDirectory) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		directories = append(directories, candidate{name: entry.Name(), mod: info.ModTime()})
	}
	if len(directories) <= keep {
		return nil
	}
	sort.Slice(directories, func(i, j int) bool {
		if directories[i].mod.Equal(directories[j].mod) {
			return directories[i].name > directories[j].name
		}
		return directories[i].mod.After(directories[j].mod)
	})
	retainedRoot := filepath.Join(root, releaseRetainedDirectory)
	if err := os.MkdirAll(retainedRoot, 0o750); err != nil {
		return err
	}
	for _, directory := range directories[keep:] {
		source := filepath.Join(root, directory.name)
		destination := filepath.Join(retainedRoot, directory.name)
		if err := moveUnique(move, source, destination); err != nil {
			return err
		}
	}
	return nil
}

func copyDirectory(source, destination string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("source is not a directory")
	}
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if relative == "." {
			return os.MkdirAll(destination, info.Mode().Perm())
		}
		if entryIsReparsePoint(path) {
			return fmt.Errorf("refusing to copy reparse point %s", relative)
		}
		target := filepath.Join(destination, relative)
		if !pathWithinOrEqual(target, destination) {
			return errors.New("copy destination escaped its root")
		}
		if entry.IsDir() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			return os.MkdirAll(target, info.Mode().Perm())
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported non-regular file %s", relative)
		}
		return copyFile(path, target)
	})
}

func copyFile(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("source is not a regular file")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
		return err
	}
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	syncErr := output.Sync()
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return err
	}
	temp, err := os.CreateTemp(directory, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(mode); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return atomicReplace(tempName, path)
}

func writeManifestAtomic(path string, data []byte, requireNew bool) error {
	if requireNew {
		if _, err := os.Stat(path); err == nil {
			return errors.New("首次安装时服务清单已经被创建")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return writeFileAtomic(path, data, 0o600)
}

func moveUnique(move func(string, string) error, source, destination string) error {
	if _, err := os.Lstat(destination); errors.Is(err, os.ErrNotExist) {
		return move(source, destination)
	} else if err != nil {
		return err
	}
	for index := 2; index < 1000; index++ {
		candidate := fmt.Sprintf("%s-%d", destination, index)
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return move(source, candidate)
		}
	}
	return errors.New("could not find an unused retained path")
}

func moveUniqueWithRetry(move func(string, string) error, source, destination string) error {
	var last error
	for attempt := 0; attempt < 6; attempt++ {
		if err := moveUnique(move, source, destination); err != nil {
			last = err
			time.Sleep(time.Duration(attempt+1) * 200 * time.Millisecond)
			continue
		}
		return nil
	}
	return last
}

func directorySize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if entryIsReparsePoint(path) {
			return errors.New("directory contains a reparse point")
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if total > math.MaxInt64-info.Size() {
			return errors.New("directory size overflow")
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func runExternalCommand(ctx context.Context, executable, directory string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, executable, args...)
	if directory != "" {
		command.Dir = directory
	}
	output := &cappedBuffer{limit: 1 << 20}
	command.Stdout = output
	command.Stderr = output
	err := command.Run()
	if ctx.Err() != nil {
		return output.Bytes(), fmt.Errorf("%s timed out: %w", filepath.Base(executable), ctx.Err())
	}
	if err != nil {
		message := strings.TrimSpace(output.String())
		if message == "" {
			return output.Bytes(), fmt.Errorf("%s %s: %w", filepath.Base(executable), strings.Join(args, " "), err)
		}
		return output.Bytes(), fmt.Errorf("%s %s: %w: %s", filepath.Base(executable), strings.Join(args, " "), err, message)
	}
	return output.Bytes(), nil
}

type cappedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *cappedBuffer) Write(data []byte) (int, error) {
	if b.buffer.Len() < b.limit {
		remaining := b.limit - b.buffer.Len()
		if len(data) > remaining {
			_, _ = b.buffer.Write(data[:remaining])
		} else {
			_, _ = b.buffer.Write(data)
		}
	}
	return len(data), nil
}

func (b *cappedBuffer) Bytes() []byte {
	return b.buffer.Bytes()
}

func (b *cappedBuffer) String() string {
	return b.buffer.String()
}

func samePath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return strings.TrimSpace(a) == strings.TrimSpace(b)
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func safeVersionName(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return "previous"
	}
	var builder strings.Builder
	for _, character := range version {
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			character == '.' || character == '-' || character == '_' || character == '+' {
			builder.WriteRune(character)
		}
	}
	if builder.Len() == 0 {
		return "previous"
	}
	return builder.String()
}

func ingressPort(ingress *IngressSpec) int {
	if ingress == nil {
		return 0
	}
	_, port, err := netSplitHostPort(ingress.Upstream)
	if err != nil {
		return 0
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		return 0
	}
	return number
}

var netSplitHostPort = net.SplitHostPort

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func minDuration(a, b time.Duration) time.Duration {
	if b <= 0 || a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func formatBytes(value int64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	div, exponent := int64(unit), 0
	for n := value / unit; n >= unit; n /= unit {
		div *= unit
		exponent++
	}
	return fmt.Sprintf("%.1f %cB", float64(value)/float64(div), "KMGTPE"[exponent])
}
