package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// winswInstaller keeps the pre-v2 Windows behaviour: a WinSW XML file under
// <installRoot>/service, the fixed WinSW executable next to it, and
// `winsw install|uninstall` for registration.
type winswInstaller struct {
	manager *Manager
}

func (i *winswInstaller) serviceDir(root string) string {
	return filepath.Join(root, "service")
}

func (i *winswInstaller) configPath(root, serviceName string) string {
	return filepath.Join(i.serviceDir(root), serviceName+".xml")
}

func (i *winswInstaller) executablePath(root, serviceName string) string {
	return filepath.Join(i.serviceDir(root), serviceName+".exe")
}

func (i *winswInstaller) Backup(record jobRecord, spec installSpec) (string, error) {
	if record.FirstInstall {
		return "", nil
	}
	source := i.configPath(record.InstallRoot, spec.ServiceName)
	if _, err := os.Stat(source); err == nil {
		destination := filepath.Join(record.InstallRoot, "config", "service-backup-"+record.ID+".xml")
		if err := copyFile(source, destination); err != nil {
			return "", fmt.Errorf("备份 Windows 服务配置：%w", err)
		}
		return destination, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("检查 Windows 服务配置：%w", err)
	}
	return "", nil
}

func (i *winswInstaller) Configure(ctx context.Context, spec installSpec) error {
	m := i.manager
	serviceDir := i.serviceDir(spec.InstallRoot)
	configPath := i.configPath(spec.InstallRoot, spec.ServiceName)
	executablePath := i.executablePath(spec.InstallRoot, spec.ServiceName)
	config, err := buildWinSWConfig(jobRecord{Job: Job{InstallRoot: spec.InstallRoot}}, spec.Release)
	if err != nil {
		return err
	}
	if err := copyFile(m.winswExe, executablePath); err != nil {
		return fmt.Errorf("安装固定 WinSW：%w", err)
	}
	if err := writeFileAtomic(configPath, config, 0o600); err != nil {
		return fmt.Errorf("写入 WinSW 配置：%w", err)
	}
	if !spec.FirstInstall {
		status := m.control.Status(ctx, spec.ServiceName)
		if status.Available && !status.Missing {
			commandCtx, cancel := context.WithTimeout(ctx, m.serviceTimeout)
			_, uninstallErr := m.runCommand(commandCtx, executablePath, serviceDir, "uninstall")
			cancel()
			if uninstallErr != nil {
				after := m.control.Status(ctx, spec.ServiceName)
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

func (i *winswInstaller) Restore(ctx context.Context, spec installSpec, backup string) error {
	target := i.configPath(spec.InstallRoot, spec.ServiceName)
	if err := copyFile(backup, target); err != nil {
		return fmt.Errorf("恢复旧 WinSW 配置：%w", err)
	}
	if err := i.manager.reinstallService(ctx, spec.InstallRoot, spec.ServiceName); err != nil {
		return fmt.Errorf("重新安装旧 Windows 服务：%w", err)
	}
	return nil
}

func (i *winswInstaller) Uninstall(ctx context.Context, spec installSpec) error {
	m := i.manager
	executablePath := i.executablePath(spec.InstallRoot, spec.ServiceName)
	if _, err := os.Stat(executablePath); err != nil {
		return nil
	}
	status := m.control.Status(ctx, spec.ServiceName)
	if status.Missing {
		return nil
	}
	commandCtx, cancel := context.WithTimeout(ctx, m.serviceTimeout)
	defer cancel()
	_, commandErr := m.runCommand(commandCtx, executablePath, i.serviceDir(spec.InstallRoot), "uninstall")
	after := m.control.Status(ctx, spec.ServiceName)
	if commandErr != nil && !after.Missing {
		return fmt.Errorf("移除 Windows 服务：%w", commandErr)
	}
	return nil
}
