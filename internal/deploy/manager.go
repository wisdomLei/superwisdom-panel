package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/ingress"
	"github.com/wisdomLei/superwisdom-panel/internal/manifest"
	"github.com/wisdomLei/superwisdom-panel/internal/registry"
)

type Options struct {
	ServicesDir       string
	DeployRoot        string
	ManagedRoots      []string
	ProtectedServices []string
	WinSWExe          string
	// ServiceUser and ServiceGroup are used by the Linux systemd installer. An
	// empty value leaves the directive out and the unit runs as root.
	ServiceUser      string
	ServiceGroup     string
	StateDir         string
	Control          control.Manager
	Audit            *audit.Logger
	Ingress          ingress.Service
	IngressDomain    string
	HTTPClient       *http.Client
	PackageMaxBytes  int64
	ReleaseRetention int
	PendingRetention time.Duration
	TokenTTL         time.Duration
	ServiceTimeout   time.Duration
	HealthTimeout    time.Duration
	Now              func() time.Time
	AvailableDisk    func(string) (uint64, error)
}

type Manager struct {
	servicesDir      string
	deployRoot       string
	winswExe         string
	serviceUser      string
	serviceGroup     string
	systemdUnitDir   string
	stateDir         string
	inboxDir         string
	jobsPath         string
	tokensPath       string
	managedRoots     []string
	protected        map[string]struct{}
	control          control.Manager
	audit            *audit.Logger
	ingress          ingress.Service
	ingressDomain    string
	httpClient       *http.Client
	packageMaxBytes  int64
	releaseRetention int
	pendingRetention time.Duration
	tokenTTL         time.Duration
	serviceTimeout   time.Duration
	healthTimeout    time.Duration
	now              func() time.Time
	availableDisk    func(string) (uint64, error)

	mu        sync.Mutex
	jobs      map[string]*jobRecord
	tokens    []tokenRecord
	activeID  string
	cleanupMu sync.Mutex

	installer      serviceInstaller
	onInvalidate   func()
	runCommand     func(context.Context, string, string, ...string) ([]byte, error)
	healthDelay    time.Duration
	movePath       func(string, string) error
	moveRetryDelay time.Duration
	writeManifest  func(string, []byte, bool) error

	// stopAppProcesses terminates processes that still run from the app
	// directory after the Windows service reports itself stopped. WinSW only
	// stops the process it started; grandchildren (for example a core process
	// spawned by the app) may survive and keep the directory locked.
	stopAppProcesses func(installRoot string, grace, wait time.Duration) (int, error)
}

func New(options Options) (*Manager, error) {
	servicesDir, err := absoluteLocalDirectory(options.ServicesDir, true)
	if err != nil {
		return nil, fmt.Errorf("services directory: %w", err)
	}
	deployRoot, err := absoluteLocalDirectory(options.DeployRoot, false)
	if err != nil {
		return nil, fmt.Errorf("deploy root: %w", err)
	}
	stateDir, err := absoluteLocalDirectory(options.StateDir, false)
	if err != nil {
		return nil, fmt.Errorf("deployment state directory: %w", err)
	}
	winswExe := strings.TrimSpace(options.WinSWExe)
	if requiresWinSW() {
		winswExe, err = absoluteLocalFile(options.WinSWExe)
		if err != nil {
			return nil, fmt.Errorf("WinSW executable: %w", err)
		}
	} else {
		// Other platforms ignore the WinSW flag even when it is inherited from
		// a shared launcher script.
		winswExe = ""
	}
	if options.Control == nil {
		return nil, errors.New("control manager is required for deployment")
	}
	if options.PackageMaxBytes <= 0 {
		options.PackageMaxBytes = DefaultPackageMaxBytes
	}
	if options.ReleaseRetention <= 0 {
		options.ReleaseRetention = DefaultReleaseRetention
	}
	if options.PendingRetention <= 0 {
		options.PendingRetention = DefaultPendingRetention
	}
	if options.TokenTTL <= 0 {
		options.TokenTTL = DefaultTokenTTL
	}
	if options.ServiceTimeout <= 0 {
		options.ServiceTimeout = 60 * time.Second
	}
	if options.HealthTimeout <= 0 {
		options.HealthTimeout = 60 * time.Second
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.AvailableDisk == nil {
		options.AvailableDisk = availableDiskBytes
	}
	if err := os.MkdirAll(deployRoot, 0o750); err != nil {
		return nil, fmt.Errorf("create deploy root: %w", err)
	}
	if err := ensureSecureDirectory(stateDir); err != nil {
		return nil, fmt.Errorf("secure deployment state directory: %w", err)
	}
	inboxDir := filepath.Join(stateDir, "inbox")
	if err := ensureSecureDirectory(inboxDir); err != nil {
		return nil, fmt.Errorf("create deployment inbox: %w", err)
	}

	roots := make([]string, 0, len(options.ManagedRoots))
	for _, raw := range options.ManagedRoots {
		root, err := absoluteLocalDirectory(raw, true)
		if err != nil {
			return nil, fmt.Errorf("managed root %q: %w", raw, err)
		}
		roots = append(roots, root)
	}
	if !withinAnyRoot(deployRoot, roots) {
		return nil, errors.New("deploy root must be inside -managed-roots")
	}
	protected := map[string]struct{}{"superwisdom.panel": {}}
	for _, value := range options.ProtectedServices {
		value = strings.TrimSpace(value)
		if value != "" {
			protected[strings.ToLower(value)] = struct{}{}
		}
	}

	client := options.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	manager := &Manager{
		servicesDir:      servicesDir,
		deployRoot:       deployRoot,
		winswExe:         winswExe,
		serviceUser:      strings.TrimSpace(options.ServiceUser),
		serviceGroup:     strings.TrimSpace(options.ServiceGroup),
		systemdUnitDir:   defaultSystemdUnitDir,
		stateDir:         stateDir,
		inboxDir:         inboxDir,
		jobsPath:         filepath.Join(stateDir, "jobs.json"),
		tokensPath:       filepath.Join(stateDir, "tokens.json"),
		managedRoots:     roots,
		protected:        protected,
		control:          options.Control,
		audit:            options.Audit,
		ingress:          options.Ingress,
		ingressDomain:    strings.ToLower(strings.TrimSpace(options.IngressDomain)),
		httpClient:       client,
		packageMaxBytes:  options.PackageMaxBytes,
		releaseRetention: options.ReleaseRetention,
		pendingRetention: options.PendingRetention,
		tokenTTL:         options.TokenTTL,
		serviceTimeout:   options.ServiceTimeout,
		healthTimeout:    options.HealthTimeout,
		now:              options.Now,
		availableDisk:    options.AvailableDisk,
		runCommand:       runExternalCommand,
		healthDelay:      750 * time.Millisecond,
		movePath:         os.Rename,
		moveRetryDelay:   500 * time.Millisecond,
		writeManifest:    writeManifestAtomic,
		stopAppProcesses: stopProcessesUnderApp,
	}
	manager.installer = newServiceInstaller(manager)
	manager.jobs, err = loadJobs(manager.jobsPath)
	if err != nil {
		return nil, err
	}
	manager.resolveJobReleases()
	manager.tokens, err = loadTokens(manager.tokensPath)
	if err != nil {
		return nil, err
	}
	manager.normalizeJobSteps()
	manager.expirePending()
	manager.recoverInterruptedJobs()
	return manager, nil
}

// resolveJobReleases restores the platform-resolved service target of persisted
// jobs. The resolved fields are never serialized, so a panel restart must
// recompute them before recovery or execution uses a job.
func (m *Manager) resolveJobReleases() {
	for _, record := range m.jobs {
		if record.Release != nil {
			record.Release.Resolve(runtime.GOOS)
		}
	}
}

func (m *Manager) SetInvalidate(hook func()) {
	m.mu.Lock()
	m.onInvalidate = hook
	m.mu.Unlock()
}

func (m *Manager) DeploymentActive() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeID != ""
}

func (m *Manager) PackageMaxBytes() int64 {
	if m == nil {
		return DefaultPackageMaxBytes
	}
	return m.packageMaxBytes
}

func (m *Manager) ActiveJobID() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeID
}

func (m *Manager) CreateToken(serviceID, label, actor, remoteIP string) (CreatedToken, error) {
	serviceID = strings.ToLower(strings.TrimSpace(serviceID))
	label = strings.TrimSpace(label)
	if !ValidID(serviceID) {
		return CreatedToken{}, deployError("invalid_service_id", "服务 ID 格式不正确", nil)
	}
	if len([]rune(label)) > 64 || strings.ContainsAny(label, "\x00\r\n") {
		return CreatedToken{}, deployError("invalid_label", "令牌名称最多 64 个字符，且不能包含控制字符", nil)
	}
	value, id, hash, err := newToken()
	if err != nil {
		return CreatedToken{}, err
	}
	now := m.now().UTC()
	record := tokenRecord{
		Token: Token{
			ID:        id,
			ServiceID: serviceID,
			Label:     label,
			CreatedAt: now,
			ExpiresAt: now.Add(m.tokenTTL),
		},
		Hash: hash,
	}
	m.mu.Lock()
	m.tokens = append(m.tokens, record)
	err = saveTokens(m.tokensPath, m.tokens)
	m.mu.Unlock()
	if err != nil {
		return CreatedToken{}, fmt.Errorf("persist deployment token: %w", err)
	}
	m.writeAudit(audit.Event{
		Actor: actor, RemoteIP: remoteIP, Action: "deployment-token-create",
		ServiceID: serviceID, Result: "succeeded",
		Details: map[string]string{"tokenId": id, "expiresAt": record.ExpiresAt.Format(time.RFC3339)},
	})
	return CreatedToken{Token: record.Token, Value: value}, nil
}

func (m *Manager) ListTokens(serviceID string) []Token {
	m.mu.Lock()
	defer m.mu.Unlock()
	serviceID = strings.ToLower(strings.TrimSpace(serviceID))
	result := make([]Token, 0, len(m.tokens))
	for _, record := range m.tokens {
		if serviceID == "" || strings.EqualFold(record.ServiceID, serviceID) {
			result = append(result, record.Token)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].CreatedAt.After(result[j].CreatedAt)
	})
	return result
}

func (m *Manager) RevokeToken(id, actor, remoteIP string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for index := range m.tokens {
		if m.tokens[index].ID != id {
			continue
		}
		if m.tokens[index].RevokedAt != nil {
			return nil
		}
		now := m.now().UTC()
		m.tokens[index].RevokedAt = &now
		if err := saveTokens(m.tokensPath, m.tokens); err != nil {
			return fmt.Errorf("persist deployment token: %w", err)
		}
		m.writeAudit(audit.Event{
			Actor: actor, RemoteIP: remoteIP, Action: "deployment-token-revoke",
			ServiceID: m.tokens[index].ServiceID, Result: "succeeded",
			Details: map[string]string{"tokenId": id},
		})
		return nil
	}
	return deployError("token_not_found", "没有找到该部署令牌", nil)
}

func (m *Manager) AuthenticateToken(raw, serviceID string) (Token, error) {
	raw = strings.TrimSpace(raw)
	serviceID = strings.ToLower(strings.TrimSpace(serviceID))
	if raw == "" {
		return Token{}, deployError("authentication_required", "缺少部署令牌", nil)
	}
	hash := tokenHash(raw)
	now := m.now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	for index := range m.tokens {
		record := &m.tokens[index]
		if !hashMatches(record.Hash, hash) {
			continue
		}
		if !activeToken(*record, now) {
			return Token{}, deployError("token_expired", "部署令牌已过期或已撤销", nil)
		}
		if !strings.EqualFold(record.ServiceID, serviceID) {
			return Token{}, deployError("token_scope", "部署令牌不能用于其他服务", nil)
		}
		if record.LastUsedAt == nil || now.Sub(*record.LastUsedAt) > time.Minute {
			lastUsed := now
			record.LastUsedAt = &lastUsed
			_ = saveTokens(m.tokensPath, m.tokens)
		}
		return record.Token, nil
	}
	return Token{}, deployError("invalid_token", "部署令牌无效", nil)
}

func (m *Manager) Upload(
	ctx context.Context,
	serviceID, expectedHash, actor string,
	body io.Reader,
) (Job, error) {
	serviceID = strings.ToLower(strings.TrimSpace(serviceID))
	expectedHash = strings.ToLower(strings.TrimSpace(expectedHash))
	m.expirePending()
	if !ValidID(serviceID) {
		return Job{}, deployError("invalid_service_id", "服务 ID 格式不正确", nil)
	}
	if len(expectedHash) != 64 {
		return Job{}, deployError("invalid_hash", "请求必须提供包的 SHA-256", nil)
	}
	now := m.now().UTC()
	jobID, err := newJobID(now)
	if err != nil {
		return Job{}, err
	}
	packagePath := filepath.Join(m.inboxDir, jobID+".zip")
	actualHash, size, err := writeUpload(packagePath, body, m.packageMaxBytes)
	if err != nil {
		return Job{}, deployError("invalid_package", "发布包上传失败", err)
	}
	if actualHash != expectedHash {
		_ = os.Remove(packagePath)
		return Job{}, deployError("hash_mismatch", "发布包哈希与请求头不一致", nil)
	}
	info, err := ValidatePackageFile(packagePath, m.packageMaxBytes)
	if err != nil {
		_ = os.Remove(packagePath)
		return Job{}, deployError("invalid_package", "发布包校验失败", err)
	}
	if info.Release.ID != serviceID {
		_ = os.Remove(packagePath)
		return Job{}, deployError("service_mismatch", "发布包中的服务 ID 与令牌不一致", nil)
	}
	if !info.Release.ServiceAvailable {
		_ = os.Remove(packagePath)
		return Job{}, deployError(
			"unsupported_platform",
			"发布包没有为当前平台声明服务目标（Windows 需要 service.windows.name，Linux 需要 service.linux.unit）",
			nil,
		)
	}
	if err := m.validateIngressDomain(info.Release); err != nil {
		_ = os.Remove(packagePath)
		return Job{}, deployError("invalid_ingress", "发布包声明的入口域名不符合控制台配置", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.expirePendingLocked()
	for _, record := range m.jobs {
		if !record.PackageExpired &&
			(record.Status == StatusUploaded || record.Status == StatusApproved || record.Status == StatusRunning) &&
			strings.EqualFold(record.ServiceID, serviceID) && hashMatches(record.PackageSHA256, actualHash) {
			_ = os.Remove(packagePath)
			return cloneJob(record.Job), nil
		}
	}
	firstInstall, previousVersion, previousTarget, previousDirectory, previousHealth, err :=
		m.inspectCurrentService(info.Release)
	if err != nil {
		_ = os.Remove(packagePath)
		return Job{}, err
	}
	installRoot := filepath.Join(m.deployRoot, info.Release.ID)
	job := jobRecord{
		Job: Job{
			ID:              jobID,
			ServiceID:       info.Release.ID,
			Name:            info.Release.Name,
			Version:         info.Release.Version,
			Status:          StatusUploaded,
			PackageSHA256:   actualHash,
			PackageBytes:    size,
			Release:         &info.Release,
			FirstInstall:    firstInstall,
			InstallRoot:     installRoot,
			TargetService:   info.Release.ServiceName,
			PreviousVersion: previousVersion,
			BackupMode:      info.Release.Backup.Mode,
			BackupKeep:      BackupKeep(info.Release),
			IngressConfig:   ingressConfig(m.ingress, info.Release),
			UploadedAt:      now,
			UpdatedAt:       now,
			UploadedBy:      actor,
			Steps:           initialSteps(),
		},
		PackagePath:       packagePath,
		PreviousHealth:    previousHealth,
		PreviousTarget:    previousTarget,
		PreviousDirectory: previousDirectory,
	}
	m.jobs[job.ID] = &job
	if err := saveJobs(m.jobsPath, m.jobs); err != nil {
		delete(m.jobs, job.ID)
		_ = os.Remove(packagePath)
		return Job{}, fmt.Errorf("persist deployment: %w", err)
	}
	m.writeAudit(audit.Event{
		Actor: actor, Action: "deployment-upload", ServiceID: serviceID,
		ServiceName: info.Release.Name, Result: "succeeded",
		Details: map[string]string{
			"jobId": jobID, "version": info.Release.Version, "sha256": actualHash,
			"firstInstall": fmt.Sprint(firstInstall),
		},
	})
	return cloneJob(job.Job), nil
}

func (m *Manager) ListJobs() []Job {
	m.expirePending()
	m.mu.Lock()
	defer m.mu.Unlock()
	return sortJobs(m.jobs)
}

func (m *Manager) GetJob(id string) (Job, error) {
	m.expirePending()
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.jobs[id]
	if !ok {
		return Job{}, deployError("deployment_not_found", "没有找到该部署任务", ErrNotFound)
	}
	return cloneJob(record.Job), nil
}

func (m *Manager) GetJobForService(id, serviceID string) (Job, error) {
	m.expirePending()
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.jobs[id]
	if !ok || !strings.EqualFold(record.ServiceID, serviceID) {
		return Job{}, deployError("deployment_not_found", "没有找到该部署任务", ErrNotFound)
	}
	return cloneJob(record.Job), nil
}

func (m *Manager) Approve(
	ctx context.Context,
	id, serviceID, packageHash, actor, remoteIP string,
) (Job, error) {
	m.expirePending()
	m.mu.Lock()
	record, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return Job{}, deployError("deployment_not_found", "没有找到该部署任务", ErrNotFound)
	}
	if m.activeID != "" {
		m.mu.Unlock()
		return Job{}, deployError("deployment_busy", "已有部署任务正在执行", nil)
	}
	if !strings.EqualFold(record.ServiceID, serviceID) ||
		!hashMatches(record.PackageSHA256, packageHash) {
		m.mu.Unlock()
		return Job{}, deployError("stale_deployment", "服务 ID 或包哈希与当前任务不一致", nil)
	}
	if record.PackageExpired {
		m.mu.Unlock()
		return Job{}, deployError("package_expired", "发布包已超过待部署保留期，请重新上传", nil)
	}
	if record.Status != StatusUploaded && !(record.Status == StatusFailed && !record.MutationStarted) {
		m.mu.Unlock()
		return Job{}, deployError("deployment_not_ready", "该部署任务当前不能批准", nil)
	}
	now := m.now().UTC()
	record.Status = StatusApproved
	record.ApprovedAt = &now
	record.ApprovedBy = actor
	record.UpdatedAt = now
	record.Error = ""
	record.Warning = ""
	record.StartedAt = nil
	record.CompletedAt = nil
	record.MutationStarted = false
	record.LayoutCreated = false
	record.AppBackupPath = ""
	record.ServiceConfigBackup = ""
	record.BackupPath = ""
	record.BackedUpDirectories = nil
	record.IngressChange = nil
	record.Steps = initialSteps()
	m.activeID = id
	if err := saveJobs(m.jobsPath, m.jobs); err != nil {
		m.activeID = ""
		m.mu.Unlock()
		return Job{}, fmt.Errorf("persist deployment approval: %w", err)
	}
	job := cloneJob(record.Job)
	m.mu.Unlock()

	m.writeAudit(audit.Event{
		Actor: actor, RemoteIP: remoteIP, Action: "deployment-approve",
		ServiceID: record.ServiceID, ServiceName: record.Name, Result: "attempted",
		Details: map[string]string{"jobId": id, "version": record.Version, "sha256": record.PackageSHA256},
	})
	go m.execute(context.WithoutCancel(ctx), id)
	return job, nil
}

func (m *Manager) Reject(id, actor, remoteIP, reason string) (Job, error) {
	m.expirePending()
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.jobs[id]
	if !ok {
		return Job{}, deployError("deployment_not_found", "没有找到该部署任务", ErrNotFound)
	}
	if m.activeID == id {
		return Job{}, deployError("deployment_busy", "部署已经开始，不能拒绝", nil)
	}
	if record.Status != StatusUploaded {
		return Job{}, deployError("deployment_not_ready", "仅待部署的任务可以拒绝", nil)
	}
	now := m.now().UTC()
	record.Status = StatusRejected
	record.RejectedBy = actor
	record.CompletedAt = &now
	record.UpdatedAt = now
	record.Error = strings.TrimSpace(reason)
	if len(record.Error) > 500 {
		record.Error = record.Error[:500]
	}
	if err := saveJobs(m.jobsPath, m.jobs); err != nil {
		return Job{}, fmt.Errorf("persist deployment rejection: %w", err)
	}
	m.writeAudit(audit.Event{
		Actor: actor, RemoteIP: remoteIP, Action: "deployment-reject",
		ServiceID: record.ServiceID, ServiceName: record.Name, Result: "succeeded",
		Message: record.Error, Details: map[string]string{"jobId": id},
	})
	return cloneJob(record.Job), nil
}

func (m *Manager) validateIngressDomain(release Release) error {
	if release.Ingress == nil {
		return nil
	}
	if m.ingressDomain == "" {
		return errors.New("控制台未配置入口域名")
	}
	host := strings.ToLower(strings.TrimSpace(release.Ingress.Host))
	prefix, ok := strings.CutSuffix(host, "."+m.ingressDomain)
	if !ok || prefix == "" || strings.Contains(prefix, ".") {
		return fmt.Errorf("入口主机必须是 *.%s 下的单层名称", m.ingressDomain)
	}
	return nil
}

func (m *Manager) inspectCurrentService(release Release) (
	firstInstall bool,
	previousVersion, previousTarget, previousDirectory, previousHealth string,
	err error,
) {
	serviceName, available := release.ServiceTarget()
	if !available || strings.TrimSpace(serviceName) == "" {
		return false, "", "", "", "", deployError(
			"unsupported_platform",
			"发布包没有为当前平台声明服务目标（Windows 需要 service.windows.name，Linux 需要 service.linux.unit）",
			nil,
		)
	}
	if m.isProtected(serviceName) {
		return false, "", "", "", "", deployError("protected", "受保护的服务不能通过部署流程修改", nil)
	}
	loaded := registry.LoadDir(m.servicesDir)
	var current *manifest.Manifest
	for index := range loaded.Services {
		if strings.EqualFold(loaded.Services[index].Manifest.ID, release.ID) {
			item := loaded.Services[index].Manifest
			current = &item
			break
		}
	}
	if current == nil {
		manifestPath := filepath.Join(m.servicesDir, release.ID+".json")
		if _, statErr := os.Stat(manifestPath); statErr == nil {
			return false, "", "", "", "", deployError("manifest_conflict", "服务清单存在但无法读取，拒绝首次安装", statErr)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return false, "", "", "", "", statErr
		}
		installRoot := filepath.Join(m.deployRoot, release.ID)
		if nonEmpty, inspectErr := directoryNonEmpty(installRoot); inspectErr != nil {
			return false, "", "", "", "", inspectErr
		} else if nonEmpty {
			return false, "", "", "", "", deployError("install_conflict", "首次安装目录已存在且不为空", nil)
		}
		status := m.control.Status(context.Background(), serviceName)
		if !status.Missing {
			return false, "", "", "", "", deployError("service_conflict", "同名服务已经存在", nil)
		}
		return true, "", "", "", "", nil
	}
	if m.isProtected(current.Control.Service) {
		return false, "", "", "", "", deployError("protected", "现有服务受保护，不能通过部署流程更新", nil)
	}
	if !current.Control.IsService() || !current.Control.ServiceAvailable || current.Management == nil {
		return false, "", "", "", "", deployError("manifest_conflict", "现有清单没有为当前平台声明服务和项目目录", nil)
	}
	if !strings.EqualFold(current.Control.Service, serviceName) {
		return false, "", "", "", "", deployError("service_mismatch", "发布包声明的服务与现有清单不一致", nil)
	}
	installRoot := filepath.Join(m.deployRoot, release.ID)
	if !strings.EqualFold(filepath.Clean(current.Management.Directory), filepath.Clean(installRoot)) {
		return false, "", "", "", "", deployError(
			"install_root_mismatch",
			"现有服务不在 SuperWisdom 部署目录中；请另开迁移窗口，不能通过更新暗中搬移",
			nil,
		)
	}
	status := m.control.Status(context.Background(), current.Control.Service)
	if !status.Available || status.Missing {
		return false, "", "", "", "", deployError("service_unavailable", "现有服务不存在或无法查询", nil)
	}
	return false, current.Version, current.Control.Service, current.Management.Directory, current.Health, nil
}

func (m *Manager) isProtected(serviceName string) bool {
	_, protected := m.protected[strings.ToLower(strings.TrimSpace(serviceName))]
	return protected
}

func (m *Manager) writeAudit(event audit.Event) {
	if m.audit == nil {
		return
	}
	_ = m.audit.Write(event)
}

func (m *Manager) recoverInterruptedJobs() {
	changed := false
	now := m.now().UTC()
	for id, record := range m.jobs {
		if record.Status != StatusApproved && record.Status != StatusRunning {
			continue
		}
		changed = true
		record.UpdatedAt = now
		if record.MutationStarted || stepState(record.Steps, StepStop) != StepPending ||
			stepState(record.Steps, StepSwitch) != StepPending {
			record.Status = StatusNeedsAttention
			record.Warning = "控制台在部署已经开始后重启。为避免覆盖数据，请先人工核对服务、程序和目录状态。"
			record.Error = "部署被控制台重启中断"
			continue
		}
		if record.FirstInstall && record.LayoutCreated {
			if _, err := m.quarantineFirstInstallLayout(id, *record); err != nil {
				record.Status = StatusNeedsAttention
				record.Warning = "首次安装的未完成目录无法安全隔离，请先人工核对。"
				record.Error = "部署在开始变更前中断；隔离安装目录失败：" + err.Error()
				continue
			}
			record.LayoutCreated = false
			record.AppBackupPath = ""
			record.ServiceConfigBackup = ""
			record.BackupPath = ""
			record.BackedUpDirectories = nil
		}
		record.Status = StatusFailed
		record.Warning = "控制台在开始变更前重启，未完成的暂存内容已保留；确认状态后可重新批准同一发布包。"
		record.Error = "部署在开始变更前中断"
	}
	if changed {
		_ = saveJobs(m.jobsPath, m.jobs)
	}
}

func (m *Manager) expirePending() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expirePendingLocked()
}

func (m *Manager) expirePendingLocked() {
	now := m.now().UTC()
	changed := false
	for _, record := range m.jobs {
		if record.PackageExpired ||
			(record.Status != StatusUploaded && record.Status != StatusRejected) ||
			record.UploadedAt.IsZero() ||
			now.Sub(record.UploadedAt) < m.pendingRetention {
			continue
		}
		source := strings.TrimSpace(record.PackagePath)
		expiredRoot := filepath.Join(m.inboxDir, "_expired")
		destination := filepath.Join(
			expiredRoot,
			record.ID+"-"+now.Format("20060102T150405.000000000Z")+".zip",
		)
		if source == "" || !pathWithin(source, m.inboxDir) {
			record.PackageExpired = true
			record.UpdatedAt = now
			record.Warning = "待部署发布包已超过保留期且原包路径无效，不能再批准。"
			changed = true
			continue
		}
		if _, err := os.Lstat(source); err == nil {
			if err := os.MkdirAll(expiredRoot, 0o700); err != nil {
				record.PackageExpired = true
				record.UpdatedAt = now
				record.Warning = "待部署发布包已过保留期且无法移入隔离区，不能再批准：" + err.Error()
				changed = true
				continue
			}
			if err := moveUnique(m.movePath, source, destination); err != nil {
				record.PackageExpired = true
				record.UpdatedAt = now
				record.Warning = "待部署发布包已过保留期且无法移入隔离区，不能再批准：" + err.Error()
				changed = true
				continue
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			record.PackageExpired = true
			record.UpdatedAt = now
			record.Warning = "待部署发布包已过保留期且无法读取，不能再批准：" + err.Error()
			changed = true
			continue
		}
		record.PackageExpired = true
		record.UpdatedAt = now
		record.Warning = "待部署发布包已超过保留期，已移入隔离区；如需部署请重新上传。"
		changed = true
		m.writeAudit(audit.Event{
			Actor: "system", Action: "deployment-package-expired",
			ServiceID: record.ServiceID, ServiceName: record.Name,
			Result: "succeeded",
			Details: map[string]string{
				"jobId": record.ID, "status": record.Status, "quarantine": destination,
			},
		})
	}
	if changed {
		_ = saveJobs(m.jobsPath, m.jobs)
	}
}

var jobStepOrder = []string{
	StepRecord, StepValidate, StepStop, StepBackup, StepSwitch,
	StepConfigure, StepStart, StepHealth, StepIngress, StepManifest, StepRollback,
}

func initialSteps() []JobStep {
	steps := make([]JobStep, 0, len(jobStepOrder))
	for _, name := range jobStepOrder {
		steps = append(steps, JobStep{Name: name, Status: StepPending})
	}
	return steps
}

// normalizeJobSteps backfills steps introduced after a job was persisted so
// older records keep rendering and recovery logic keeps working.
func (m *Manager) normalizeJobSteps() {
	changed := false
	for _, record := range m.jobs {
		if ensureJobSteps(record) {
			changed = true
		}
	}
	if changed {
		_ = saveJobs(m.jobsPath, m.jobs)
	}
}

func ensureJobSteps(record *jobRecord) bool {
	byName := make(map[string]JobStep, len(record.Steps))
	for _, step := range record.Steps {
		byName[step.Name] = step
	}
	missing := false
	for _, name := range jobStepOrder {
		if _, ok := byName[name]; !ok {
			missing = true
			break
		}
	}
	if !missing {
		return false
	}
	terminal := record.Status == StatusSucceeded ||
		record.Status == StatusFailed ||
		record.Status == StatusRejected ||
		record.Status == StatusNeedsAttention
	known := make(map[string]struct{}, len(jobStepOrder))
	for _, name := range jobStepOrder {
		known[name] = struct{}{}
	}
	steps := make([]JobStep, 0, len(jobStepOrder)+len(record.Steps))
	for _, name := range jobStepOrder {
		if step, ok := byName[name]; ok {
			steps = append(steps, step)
			continue
		}
		step := JobStep{Name: name, Status: StepPending}
		if terminal {
			step.Status = StepSkipped
			step.Message = "旧任务未包含该步骤"
		}
		steps = append(steps, step)
	}
	for _, step := range record.Steps {
		if _, ok := known[step.Name]; !ok {
			steps = append(steps, step)
		}
	}
	record.Steps = steps
	return true
}

func stepState(steps []JobStep, name string) string {
	for _, step := range steps {
		if step.Name == name {
			return step.Status
		}
	}
	return ""
}

func (m *Manager) setStep(record *jobRecord, name, status, message string) {
	now := m.now().UTC()
	for index := range record.Steps {
		if record.Steps[index].Name == name {
			record.Steps[index].Status = status
			record.Steps[index].Message = message
			record.Steps[index].At = &now
			break
		}
	}
	record.UpdatedAt = now
	if err := saveJobs(m.jobsPath, m.jobs); err != nil {
		record.Warning = "任务状态未能持久化：" + err.Error()
	}
	m.notifyChange()
}

func (m *Manager) updateJob(id string, update func(*jobRecord)) (jobRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.jobs[id]
	if !ok {
		return jobRecord{}, false
	}
	update(record)
	record.UpdatedAt = m.now().UTC()
	if err := saveJobs(m.jobsPath, m.jobs); err != nil {
		record.Warning = "任务状态未能持久化：" + err.Error()
	}
	m.notifyChangeLocked()
	return *record, true
}

func (m *Manager) notifyChange() {
	m.mu.Lock()
	m.notifyChangeLocked()
	m.mu.Unlock()
}

func (m *Manager) notifyChangeLocked() {
	if m.onInvalidate != nil {
		m.onInvalidate()
	}
}

func writeUpload(path string, body io.Reader, limit int64) (string, int64, error) {
	if strings.TrimSpace(path) == "" {
		return "", 0, errors.New("upload path is required")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(body, limit+1))
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(path)
		return "", 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return "", 0, closeErr
	}
	if written > limit {
		_ = os.Remove(path)
		return "", 0, fmt.Errorf("package exceeds %d bytes", limit)
	}
	return hex.EncodeToString(hash.Sum(nil)), written, nil
}

func directoryNonEmpty(path string) (bool, error) {
	entries, err := os.ReadDir(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(entries) > 0, nil
}

func absoluteLocalDirectory(raw string, allowRoot bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("path is required")
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`) {
		return "", errors.New("must be an absolute local path, not UNC")
	}
	if !filepath.IsAbs(raw) {
		return "", errors.New("must be an absolute local path")
	}
	clean := filepath.Clean(raw)
	if problem := localAbsolutePathProblem(clean, allowRoot); problem != "" {
		return "", errors.New(problem)
	}
	return clean, nil
}

func absoluteLocalFile(raw string) (string, error) {
	path, err := absoluteLocalDirectory(raw, false)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("must point to a regular file")
	}
	return path, nil
}

func withinAnyRoot(path string, roots []string) bool {
	for _, root := range roots {
		if pathWithinOrEqual(path, root) {
			return true
		}
	}
	return false
}

// ingressConfig returns the nginx site that SuperWisdom will write during the
// deployment, for display in the approval dialog.
func ingressConfig(service ingress.Service, release Release) string {
	if service == nil || release.Ingress == nil {
		return ""
	}
	return service.Example(ingress.Site{
		ServiceID: release.ID,
		Host:      release.Ingress.Host,
		Upstream:  release.Ingress.Upstream,
	})
}
