package deploy

import (
	"errors"
	"fmt"
	"time"
)

const (
	DefaultPackageMaxBytes  int64 = 512 << 20
	DefaultReleaseRetention       = 3
	DefaultPendingRetention       = 7 * 24 * time.Hour
	DefaultTokenTTL               = 90 * 24 * time.Hour

	StatusUploaded       = "uploaded"
	StatusApproved       = "approved"
	StatusRunning        = "running"
	StatusSucceeded      = "succeeded"
	StatusFailed         = "failed"
	StatusRejected       = "rejected"
	StatusNeedsAttention = "needs-attention"

	StepRecord    = "record-operation"
	StepValidate  = "validate-package"
	StepStop      = "stop-service"
	StepBackup    = "backup-data"
	StepSwitch    = "activate-release"
	StepConfigure = "configure-service"
	StepStart     = "start-service"
	StepHealth    = "health-check"
	StepIngress   = "configure-ingress"
	StepManifest  = "publish-manifest"
	StepRollback  = "rollback"

	StepPending    = "pending"
	StepRunning    = "running"
	StepSucceeded  = "succeeded"
	StepSkipped    = "skipped"
	StepFailed     = "failed"
	StepRolledBack = "rolled-back"
)

var (
	ErrNotEnabled = errors.New("deployment is not enabled")
	ErrNotFound   = errors.New("deployment not found")
)

// Job is the administrator-visible state of one uploaded release. The Release
// field is omitted from public service responses; it is only returned by
// authenticated deployment APIs.
type Job struct {
	ID              string     `json:"id"`
	ServiceID       string     `json:"serviceId"`
	Name            string     `json:"name"`
	Version         string     `json:"version"`
	Status          string     `json:"status"`
	PackageSHA256   string     `json:"packageSha256"`
	PackageBytes    int64      `json:"packageBytes"`
	Release         *Release   `json:"release,omitempty"`
	FirstInstall    bool       `json:"firstInstall"`
	InstallRoot     string     `json:"installRoot,omitempty"`
	TargetService   string     `json:"targetService"`
	PreviousVersion string     `json:"previousVersion,omitempty"`
	BackupMode      string     `json:"backupMode"`
	BackupKeep      int        `json:"backupKeep,omitempty"`
	IngressConfig   string     `json:"ingressConfig,omitempty"`
	UploadedAt      time.Time  `json:"uploadedAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
	ApprovedAt      *time.Time `json:"approvedAt,omitempty"`
	StartedAt       *time.Time `json:"startedAt,omitempty"`
	CompletedAt     *time.Time `json:"completedAt,omitempty"`
	UploadedBy      string     `json:"uploadedBy,omitempty"`
	ApprovedBy      string     `json:"approvedBy,omitempty"`
	RejectedBy      string     `json:"rejectedBy,omitempty"`
	Error           string     `json:"error,omitempty"`
	Warning         string     `json:"warning,omitempty"`
	PackageExpired  bool       `json:"packageExpired,omitempty"`
	Steps           []JobStep  `json:"steps"`
}

type JobStep struct {
	Name    string     `json:"name"`
	Status  string     `json:"status"`
	Message string     `json:"message,omitempty"`
	At      *time.Time `json:"at,omitempty"`
}

type Token struct {
	ID         string     `json:"id"`
	ServiceID  string     `json:"serviceId"`
	Label      string     `json:"label,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
}

type CreatedToken struct {
	Token
	Value string `json:"token"`
}

// Error carries a stable code for HTTP mapping. Job is populated when an
// operation stopped after making progress.
type Error struct {
	Code    string
	Message string
	Job     *Job
	Cause   error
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

func deployError(code, message string, cause error) *Error {
	return &Error{Code: code, Message: message, Cause: cause}
}

func cloneJob(job Job) Job {
	copy := job
	if job.Release != nil {
		release := *job.Release
		copy.Release = &release
	}
	copy.Steps = append([]JobStep(nil), job.Steps...)
	return copy
}
