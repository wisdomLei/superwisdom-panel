package management

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
)

const operationRecordVersion = 1

func (m *Manager) lockFor(id string) *sync.Mutex {
	key := strings.ToLower(id)
	m.locksMu.Lock()
	defer m.locksMu.Unlock()
	lock := m.locks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		m.locks[key] = lock
	}
	return lock
}

func (m *Manager) operationPath(id string) string {
	return filepath.Join(m.stateDir, strings.ToLower(id)+".json")
}

func (m *Manager) loadOperation(id string) (*operationRecord, error) {
	if !safeID(id) {
		return nil, newError("service_not_found", "没有找到该服务", nil)
	}
	data, err := os.ReadFile(m.operationPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, newError("operation_state_unavailable", "无法读取卸载操作状态", err)
	}
	var record operationRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, newError("operation_state_corrupt", "卸载操作状态文件已损坏", err)
	}
	if record.Version != operationRecordVersion || !strings.EqualFold(record.ID, id) {
		return nil, newError("operation_state_corrupt", "卸载操作状态文件版本或服务标识不匹配", nil)
	}
	return &record, nil
}

func (m *Manager) saveOperation(record *operationRecord) error {
	if record == nil {
		return errors.New("operation record is required")
	}
	if m.saveState != nil {
		return m.saveState(record)
	}
	if err := m.prepareSecureDirectory(m.stateDir); err != nil {
		return fmt.Errorf("prepare operation state directory: %w", err)
	}
	record.Version = operationRecordVersion
	record.UpdatedAt = m.now().UTC()
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("encode operation state: %w", err)
	}
	data = append(data, '\n')
	temp, err := os.CreateTemp(m.stateDir, "."+strings.ToLower(record.ID)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create operation state: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("set operation state permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write operation state: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync operation state: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close operation state: %w", err)
	}
	if err := atomicReplace(tempName, m.operationPath(record.ID)); err != nil {
		return fmt.Errorf("replace operation state: %w", err)
	}
	return nil
}

func newOperation(
	itemID, serviceName, target, directory, manifestPath, quarantinePath, archivePath string,
	originallyRunning bool,
	now time.Time,
) *operationRecord {
	record := &operationRecord{
		Version:           operationRecordVersion,
		ID:                itemID,
		ServiceName:       serviceName,
		Target:            target,
		Directory:         directory,
		ManifestPath:      manifestPath,
		QuarantinePath:    quarantinePath,
		ArchivePath:       archivePath,
		State:             OperationAttempted,
		OriginallyRunning: originallyRunning,
		StartedAt:         now.UTC(),
		UpdatedAt:         now.UTC(),
	}
	for _, name := range []string{StepStop, StepMove, StepDelete, StepIngress, StepArchive} {
		record.Steps = append(record.Steps, StepResult{Name: name, Status: StepPending})
	}
	return record
}

func (m *Manager) writeUninstallAudit(record *operationRecord, actor, remoteIP, result, message string) error {
	if m.audit == nil {
		return nil
	}
	details := map[string]string{
		"directory":      record.Directory,
		"manifest":       record.ManifestPath,
		"quarantinePath": record.QuarantinePath,
		"archivePath":    record.ArchivePath,
		"target":         record.Target,
		"operationState": record.State,
	}
	for _, step := range record.Steps {
		value := step.Status
		if step.Message != "" {
			value += ": " + step.Message
		}
		details["step."+step.Name] = value
	}
	return m.audit.Write(audit.Event{
		Actor:       actor,
		RemoteIP:    remoteIP,
		Action:      "uninstall",
		ServiceID:   record.ID,
		ServiceName: record.ServiceName,
		Result:      result,
		Message:     message,
		Details:     details,
	})
}

func (m *Manager) operationError(record *operationRecord, code, message string, cause error) *Error {
	result := newError(code, message, cause)
	if record != nil {
		result.Operation = record.view()
	}
	return result
}
