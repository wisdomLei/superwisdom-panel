package management

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
)

const defaultRetentionSweepInterval = time.Hour

// StartRetentionWorker scans immediately and then hourly until the context is
// cancelled. The fixed seven-day period is measured from uninstall completion,
// not from the last state-file write.
func (m *Manager) StartRetentionWorker(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = defaultRetentionSweepInterval
	}
	go func() {
		if err := m.RunRetentionSweep(ctx); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("retired service retention sweep failed", "error", err)
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := m.RunRetentionSweep(ctx); err != nil && !errors.Is(err, context.Canceled) {
					slog.Error("retired service retention sweep failed", "error", err)
				}
			}
		}
	}()
}

// RunRetentionSweep permanently removes due quarantine records through the
// same preflight and audited pipeline used by an administrator. Records that
// cannot be deleted safely stay on disk and are reported as blocked by the API.
func (m *Manager) RunRetentionSweep(ctx context.Context) error {
	m.retentionSweepMu.Lock()
	defer m.retentionSweepMu.Unlock()

	records, err := m.completedRetiredRecords()
	if err != nil {
		return err
	}
	jobs, err := m.loadRetiredDeletions()
	if err != nil {
		return err
	}
	latest := latestRetiredDeletions(jobs)
	now := m.now().UTC()

	sort.Slice(records, func(i, j int) bool {
		left := records[i].operation.completedTime()
		right := records[j].operation.completedTime()
		if left.Equal(right) {
			return strings.ToLower(records[i].key) < strings.ToLower(records[j].key)
		}
		return left.Before(right)
	})

	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		completedAt := record.operation.completedTime()
		if completedAt.IsZero() {
			continue
		}
		expiresAt := completedAt.Add(retiredRetentionPeriod)
		if now.Before(expiresAt) {
			continue
		}
		previous := latest[strings.ToLower(record.key)]
		if previous != nil &&
			(previous.State == RetiredDeleteQueued || previous.State == RetiredDeleteRunning) {
			continue
		}

		job, startErr := m.startRetiredDelete(
			ctx,
			record.key,
			recordDeleteRequest(record),
			"system:retention",
			"",
			RetiredDeleteTriggerRetention,
		)
		if startErr != nil {
			var operationErr *Error
			if errors.As(startErr, &operationErr) &&
				operationErr.Code == "retired_delete_conflict" {
				return nil
			}
			m.writeRetentionBlockedAudit(record, expiresAt, startErr)
			continue
		}
		if _, waitErr := m.waitRetiredDeletion(ctx, job.ID); waitErr != nil {
			return waitErr
		}
	}
	return nil
}

func (m *Manager) waitRetiredDeletion(
	ctx context.Context,
	jobID string,
) (RetiredDeletionJob, error) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		job, err := m.RetiredDeletion(ctx, jobID)
		if err != nil {
			return RetiredDeletionJob{}, err
		}
		switch job.State {
		case RetiredDeleteSucceeded, RetiredDeleteFailed, RetiredDeleteNeedsAttention:
			return job, nil
		}
		select {
		case <-ctx.Done():
			return RetiredDeletionJob{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (m *Manager) writeRetentionBlockedAudit(
	record retiredRecord,
	expiresAt time.Time,
	reason error,
) {
	if m.audit == nil {
		return
	}
	message := deletionMessage(reason)
	if message == "" {
		message = "隔离记录已到期，但安全校验未通过，文件保持原状"
	}
	err := m.audit.Write(audit.Event{
		Actor:       "system:retention",
		Action:      "retired-retention",
		ServiceID:   record.operation.ID,
		ServiceName: record.operation.ServiceName,
		Result:      "blocked",
		Message:     message,
		Details: map[string]string{
			"key":              record.key,
			"target":           record.operation.Target,
			"directory":        record.operation.Directory,
			"quarantinePath":   record.operation.QuarantinePath,
			"archivePath":      record.operation.ArchivePath,
			"completedAt":      record.operation.completedTime().Format(time.RFC3339Nano),
			"expiresAt":        expiresAt.Format(time.RFC3339Nano),
			"retentionState":   RetentionStateBlocked,
			"operationUpdated": record.operation.UpdatedAt.Format(time.RFC3339Nano),
			"trigger":          RetiredDeleteTriggerRetention,
		},
	})
	if err != nil {
		slog.Warn("could not write retention blocked audit", "service", record.operation.ID, "error", err)
	}
}
