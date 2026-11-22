package management

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type LogCleanupPlan struct {
	Declared       bool      `json:"declared"`
	Directory      string    `json:"directory,omitempty"`
	Files          []LogFile `json:"files"`
	FilesTruncated bool      `json:"filesTruncated"`
	TotalBytes     int64     `json:"totalBytes"`
}

type LogCleanupItemError struct {
	Path   string `json:"path"`
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}

type LogCleanupResult struct {
	Requested  int                   `json:"requested"`
	Cleared    int                   `json:"cleared"`
	BytesFreed int64                 `json:"bytesFreed"`
	Missing    []string              `json:"missing,omitempty"`
	Skipped    []LogCleanupItemError `json:"skipped,omitempty"`
	Failed     []LogCleanupItemError `json:"failed,omitempty"`
}

// PlanLogCleanup lists the files the log viewer can see for one service. It
// uses exactly the same directory resolution and file filters as Logs, so a
// cleanup can never touch anything outside the declared log directory.
func (m *Manager) PlanLogCleanup(ctx context.Context, id string) (LogCleanupPlan, error) {
	item, _, err := m.loadManifest(id)
	if err != nil {
		return LogCleanupPlan{}, err
	}
	if item.Management == nil || item.Management.Logs == nil {
		return LogCleanupPlan{Declared: false, Files: []LogFile{}}, nil
	}
	root, err := logDirectory(item)
	if err != nil {
		return LogCleanupPlan{}, err
	}
	files, truncated, err := collectLogFiles(ctx, root)
	if err != nil {
		return LogCleanupPlan{}, err
	}
	var total int64
	for _, file := range files {
		total += file.Size
	}
	return LogCleanupPlan{
		Declared:       true,
		Directory:      root,
		Files:          files,
		FilesTruncated: truncated,
		TotalBytes:     total,
	}, nil
}

// CleanupLogs truncates every visible log file to zero bytes. Files are kept
// (WinSW or the application may still hold them open); locked files are
// reported instead of failing the whole operation.
func (m *Manager) CleanupLogs(ctx context.Context, id string) (LogCleanupResult, error) {
	lock := m.lockFor(id)
	lock.Lock()
	defer lock.Unlock()

	record, err := m.loadOperation(id)
	if err != nil {
		return LogCleanupResult{}, err
	}
	if record != nil && record.State != OperationCompleted {
		return LogCleanupResult{}, newError("cleanup_blocked", "该服务有未完成的卸载操作，暂时不能清理", nil)
	}

	plan, err := m.PlanLogCleanup(ctx, id)
	if err != nil {
		return LogCleanupResult{}, err
	}
	result := LogCleanupResult{Requested: len(plan.Files)}
	if !plan.Declared {
		return result, nil
	}
	for _, file := range plan.Files {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		normalized, err := normalizeRequestedLogFile(file.Path)
		if err != nil {
			result.Failed = append(result.Failed, LogCleanupItemError{
				Path: file.Path, Error: err.Error(),
			})
			continue
		}
		selectable, err := selectableLogFile(plan.Directory, normalized)
		if err != nil {
			result.Failed = append(result.Failed, LogCleanupItemError{
				Path: file.Path, Error: err.Error(),
			})
			continue
		}
		if !selectable {
			result.Missing = append(result.Missing, file.Path)
			continue
		}
		full := filepath.Join(plan.Directory, filepath.FromSlash(normalized))
		if err := m.truncateLogFile(full); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				result.Missing = append(result.Missing, file.Path)
				continue
			}
			if isLogFileBusy(err) {
				result.Skipped = append(result.Skipped, LogCleanupItemError{
					Path: file.Path, Reason: "locked",
				})
				continue
			}
			result.Failed = append(result.Failed, LogCleanupItemError{
				Path: file.Path, Error: err.Error(),
			})
			continue
		}
		result.Cleared++
		result.BytesFreed += file.Size
	}
	return result, nil
}

func (m *Manager) truncateLogFile(path string) error {
	if m.truncateFile != nil {
		return m.truncateFile(path)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	if err := file.Truncate(0); err != nil {
		_ = file.Close()
		return fmt.Errorf("truncate %s: %w", filepath.Base(path), err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync %s: %w", filepath.Base(path), err)
	}
	return file.Close()
}
