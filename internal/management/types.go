package management

import (
	"context"
	"fmt"
	"time"
)

const (
	StepStop    = "stop-service"
	StepMove    = "move-directory"
	StepDelete  = "delete-service"
	StepIngress = "remove-ingress"
	StepArchive = "archive-manifest"

	RetiredDeleteStepRecord          = "record-delete"
	RetiredDeleteStepPreflight       = "preflight"
	RetiredDeleteStepStageDirectory  = "stage-directory"
	RetiredDeleteStepRemoveDirectory = "remove-directory"
	RetiredDeleteStepRemoveArchive   = "remove-archive"
	RetiredDeleteStepRemoveState     = "remove-uninstall-state"

	StepPending    = "pending"
	StepRunning    = "running"
	StepSucceeded  = "succeeded"
	StepSkipped    = "skipped"
	StepFailed     = "failed"
	StepRolledBack = "rolled-back"

	OperationAttempted      = "attempted"
	OperationPartial        = "partial"
	OperationCompleted      = "completed"
	OperationFailed         = "failed"
	OperationNeedsAttention = "needs-attention"

	RetiredDeleteQueued         = "queued"
	RetiredDeleteRunning        = "running"
	RetiredDeleteSucceeded      = "succeeded"
	RetiredDeleteFailed         = "failed"
	RetiredDeleteNeedsAttention = "needs-attention"

	RetiredDeleteTriggerManual    = "manual"
	RetiredDeleteTriggerRetention = "retention"

	RetentionStatePending  = "pending"
	RetentionStateDue      = "due"
	RetentionStateDeleting = "deleting"
	RetentionStateBlocked  = "blocked"
)

// Service is the authenticated management surface consumed by the HTTP layer.
type Service interface {
	Info(ctx context.Context, id string, refreshSize bool) (Info, error)
	Logs(ctx context.Context, id, file string) (LogsPage, error)
	PlanLogCleanup(ctx context.Context, id string) (LogCleanupPlan, error)
	CleanupLogs(ctx context.Context, id string) (LogCleanupResult, error)
	Uninstall(ctx context.Context, id string, request UninstallRequest, actor, remoteIP string) (Result, error)
	Retired(ctx context.Context) ([]RetiredService, error)
	RetiredInfo(ctx context.Context, key string) (RetiredService, error)
	StartRetiredDelete(
		ctx context.Context,
		key string,
		request RetiredDeleteRequest,
		actor string,
		remoteIP string,
	) (RetiredDeletionJob, error)
	RetiredDeletion(ctx context.Context, jobID string) (RetiredDeletionJob, error)
}

type Info struct {
	ID                   string         `json:"id"`
	Directory            string         `json:"directory,omitempty"`
	DirectoryExists      bool           `json:"directoryExists"`
	DirectoryIsDirectory bool           `json:"directoryIsDirectory"`
	LastModified         *time.Time     `json:"lastModified,omitempty"`
	Size                 SizeInfo       `json:"size"`
	ManagedRoot          string         `json:"managedRoot,omitempty"`
	QuarantineRoot       string         `json:"quarantineRoot,omitempty"`
	Target               string         `json:"target"`
	Protected            bool           `json:"protected"`
	Logs                 LogsInfo       `json:"logs"`
	Uninstall            UninstallInfo  `json:"uninstall"`
	Operation            *OperationInfo `json:"operation,omitempty"`
}

type SizeInfo struct {
	Status    string     `json:"status"`
	Bytes     *int64     `json:"bytes,omitempty"`
	ScannedAt *time.Time `json:"scannedAt,omitempty"`
	Error     string     `json:"error,omitempty"`
}

type UninstallInfo struct {
	Declared  bool   `json:"declared"`
	Mode      string `json:"mode,omitempty"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type LogsInfo struct {
	Declared bool `json:"declared"`
}

type LogFile struct {
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

type LogsPage struct {
	ID             string    `json:"id"`
	Files          []LogFile `json:"files"`
	Selected       string    `json:"selected"`
	Content        string    `json:"content"`
	Truncated      bool      `json:"truncated"`
	FilesTruncated bool      `json:"filesTruncated"`
}

type UninstallRequest struct {
	ConfirmID string `json:"confirmId"`
	Directory string `json:"directory"`
	Target    string `json:"target"`
}

type StepResult struct {
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Message string    `json:"message,omitempty"`
	At      time.Time `json:"at,omitempty"`
}

type OperationInfo struct {
	State          string       `json:"state"`
	StartedAt      time.Time    `json:"startedAt"`
	UpdatedAt      time.Time    `json:"updatedAt"`
	QuarantinePath string       `json:"quarantinePath,omitempty"`
	Error          string       `json:"error,omitempty"`
	CanResume      bool         `json:"canResume"`
	Steps          []StepResult `json:"steps"`
}

type Result struct {
	ID             string       `json:"id"`
	State          string       `json:"state"`
	Message        string       `json:"message"`
	QuarantinePath string       `json:"quarantinePath,omitempty"`
	Warning        string       `json:"warning,omitempty"`
	Steps          []StepResult `json:"steps"`
}

type RetiredDeleteRequest struct {
	ConfirmID          string    `json:"confirmId"`
	QuarantinePath     string    `json:"quarantinePath"`
	ArchivePath        string    `json:"archivePath"`
	OperationUpdatedAt time.Time `json:"operationUpdatedAt"`
}

type RetiredService struct {
	Key                string              `json:"key"`
	ID                 string              `json:"id"`
	ServiceName        string              `json:"serviceName"`
	Target             string              `json:"target"`
	QuarantinePath     string              `json:"quarantinePath"`
	ArchivePath        string              `json:"archivePath"`
	CompletedAt        time.Time           `json:"completedAt"`
	OperationUpdatedAt time.Time           `json:"operationUpdatedAt"`
	ExpiresAt          time.Time           `json:"expiresAt"`
	RetentionState     string              `json:"retentionState"`
	Size               SizeInfo            `json:"size"`
	Deletion           *RetiredDeletionJob `json:"deletion,omitempty"`
	CanDelete          bool                `json:"canDelete"`
	Reason             string              `json:"reason,omitempty"`
}

type RetiredDeletionJob struct {
	ID             string       `json:"id"`
	Key            string       `json:"key"`
	ServiceID      string       `json:"serviceId"`
	ServiceName    string       `json:"serviceName"`
	Target         string       `json:"target"`
	State          string       `json:"state"`
	Trigger        string       `json:"trigger"`
	StartedAt      time.Time    `json:"startedAt"`
	UpdatedAt      time.Time    `json:"updatedAt"`
	CompletedAt    *time.Time   `json:"completedAt,omitempty"`
	Error          string       `json:"error,omitempty"`
	CanRetry       bool         `json:"canRetry"`
	CanResume      bool         `json:"canResume"`
	Steps          []StepResult `json:"steps"`
	StagedPath     string       `json:"stagedPath,omitempty"`
	QuarantinePath string       `json:"quarantinePath"`
	ArchivePath    string       `json:"archivePath"`
}

type operationRecord struct {
	Version           int          `json:"version"`
	ID                string       `json:"id"`
	ServiceName       string       `json:"serviceName"`
	Target            string       `json:"target"`
	Directory         string       `json:"directory"`
	ManifestPath      string       `json:"manifestPath"`
	QuarantinePath    string       `json:"quarantinePath"`
	ArchivePath       string       `json:"archivePath"`
	State             string       `json:"state"`
	OriginallyRunning bool         `json:"originallyRunning"`
	StartedAt         time.Time    `json:"startedAt"`
	UpdatedAt         time.Time    `json:"updatedAt"`
	CompletedAt       *time.Time   `json:"completedAt,omitempty"`
	Error             string       `json:"error,omitempty"`
	Steps             []StepResult `json:"steps"`
}

// completedTime keeps records written before CompletedAt was introduced
// working. saveOperation updates UpdatedAt on every write, so only new
// successful operations get a stable retention anchor.
func (o *operationRecord) completedTime() time.Time {
	if o == nil {
		return time.Time{}
	}
	if o.CompletedAt != nil {
		return o.CompletedAt.UTC()
	}
	return o.UpdatedAt.UTC()
}

func (o *operationRecord) view() *OperationInfo {
	if o == nil {
		return nil
	}
	return &OperationInfo{
		State:          o.State,
		StartedAt:      o.StartedAt,
		UpdatedAt:      o.UpdatedAt,
		QuarantinePath: o.QuarantinePath,
		Error:          o.Error,
		CanResume:      canResume(o),
		Steps:          append([]StepResult(nil), o.Steps...),
	}
}

func canResume(o *operationRecord) bool {
	if o == nil || o.State == OperationCompleted || o.State == OperationNeedsAttention {
		return false
	}
	return o.State == OperationAttempted ||
		o.State == OperationPartial ||
		o.State == OperationFailed
}

func stepStatus(o *operationRecord, name string) string {
	if o == nil {
		return ""
	}
	for _, step := range o.Steps {
		if step.Name == name {
			return step.Status
		}
	}
	return ""
}

func setStep(o *operationRecord, name, status, message string, now time.Time) {
	for index := range o.Steps {
		if o.Steps[index].Name == name {
			o.Steps[index].Status = status
			o.Steps[index].Message = message
			o.Steps[index].At = now
			return
		}
	}
	o.Steps = append(o.Steps, StepResult{Name: name, Status: status, Message: message, At: now})
}

// Error is safe to map onto an HTTP response. Operation is included so the UI
// can show exactly which steps completed and offer a safe retry.
type Error struct {
	Code      string
	Message   string
	Operation *OperationInfo
	Deletion  *RetiredDeletionJob
	Cause     error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Cause)
	}
	return e.Message
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func newError(code, message string, cause error) *Error {
	return &Error{Code: code, Message: message, Cause: cause}
}
