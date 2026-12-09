package management

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/ingress"
	"github.com/wisdomLei/superwisdom-panel/internal/manifest"
	"github.com/wisdomLei/superwisdom-panel/internal/registry"
)

const (
	defaultSizeTimeout        = 3 * time.Second
	defaultSizeCacheTTL       = 60 * time.Second
	defaultActiveSizeTimeout  = 5 * time.Minute
	defaultActiveSizeCacheTTL = 10 * time.Minute
)

type Options struct {
	ServicesDir       string
	ManagedRoots      []string
	ProtectedServices []string
	StateDir          string
	RetiredDir        string
	RetiredDeleteDir  string
	Control           control.Manager
	Audit             *audit.Logger
	Ingress           ingress.Service
	ActionTimeout     time.Duration
	SizeTimeout       time.Duration
	SizeCacheTTL      time.Duration
	Now               func() time.Time

	// SkipPermissionHardening is a test seam. Production must leave it false.
	SkipPermissionHardening bool
}

type Manager struct {
	servicesDir      string
	managedRoots     []string
	protected        map[string]struct{}
	stateDir         string
	retiredDir       string
	retiredDeleteDir string
	control          control.Manager
	audit            *audit.Logger
	ingress          ingress.Service
	actionTimeout    time.Duration
	sizeTimeout      time.Duration
	sizeCacheTTL     time.Duration
	now              func() time.Time
	hardenPerms      bool

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex

	sizeMu    sync.Mutex
	sizeCache map[string]sizeCacheEntry

	activeSizeMu       sync.Mutex
	activeSizeCache    map[string]sizeCacheEntry
	activeScans        map[string]struct{}
	activeSizeTimeout  time.Duration
	activeSizeCacheTTL time.Duration
	sizeContext        context.Context

	retiredDeleteMu     sync.Mutex
	retiredStateMu      sync.RWMutex
	activeRetiredDelete string
	retentionSweepMu    sync.Mutex

	// Test seams. Production always leaves these nil and uses the fixed
	// same-volume quarantine location and real filesystem operations.
	// quarantineRootFor and sameVolumeFor are test seams; production uses the
	// platform volume rules.
	quarantineRootFor func(string) string
	sameVolumeFor     func(string, string) bool
	moveDirectory     func(string, string) error
	archiveFile       func(string, string) error
	saveState         func(*operationRecord) error
	scanSize          func(context.Context, string) (int64, error)
	removeTree        func(string) error
	removeFile        func(string) error
	truncateFile      func(string) error
}

type sizeCacheEntry struct {
	Status    string
	Bytes     *int64
	ScannedAt time.Time
	Error     string
}

type directoryInspection struct {
	Clean          string
	Exists         bool
	IsDirectory    bool
	LastModified   *time.Time
	Volume         string
	QuarantineRoot string
	ReparsePoint   bool
	Problem        string
}

func New(options Options) (*Manager, error) {
	servicesDir, err := absoluteDirectory(options.ServicesDir, false)
	if err != nil {
		return nil, fmt.Errorf("services directory: %w", err)
	}
	stateDir, err := absoluteDirectory(options.StateDir, false)
	if err != nil {
		return nil, fmt.Errorf("state directory: %w", err)
	}
	retiredDir, err := absoluteDirectory(options.RetiredDir, false)
	if err != nil {
		return nil, fmt.Errorf("retired manifest directory: %w", err)
	}
	retiredDeleteDir := strings.TrimSpace(options.RetiredDeleteDir)
	if retiredDeleteDir == "" {
		retiredDeleteDir = filepath.Join(filepath.Dir(stateDir), "retired-delete.d")
	}
	retiredDeleteDir, err = absoluteDirectory(retiredDeleteDir, false)
	if err != nil {
		return nil, fmt.Errorf("retired deletion state directory: %w", err)
	}
	if options.Control == nil {
		return nil, errors.New("control manager is required")
	}
	hardenPerms := !options.SkipPermissionHardening
	if err := prepareDirectory(stateDir, hardenPerms); err != nil {
		return nil, fmt.Errorf("prepare state directory: %w", err)
	}
	if err := prepareDirectory(retiredDir, hardenPerms); err != nil {
		return nil, fmt.Errorf("prepare retired manifest directory: %w", err)
	}
	if err := prepareDirectory(retiredDeleteDir, hardenPerms); err != nil {
		return nil, fmt.Errorf("prepare retired deletion state directory: %w", err)
	}

	roots := make([]string, 0, len(options.ManagedRoots))
	for _, raw := range options.ManagedRoots {
		root, err := absoluteDirectory(raw, true)
		if err != nil {
			return nil, fmt.Errorf("managed root %q: %w", raw, err)
		}
		roots = append(roots, root)
	}
	protected := map[string]struct{}{"superwisdom.panel": {}}
	for _, name := range options.ProtectedServices {
		name = strings.TrimSpace(name)
		if name != "" {
			protected[strings.ToLower(name)] = struct{}{}
		}
	}
	if options.SizeTimeout <= 0 {
		options.SizeTimeout = defaultSizeTimeout
	}
	if options.ActionTimeout <= 0 {
		options.ActionTimeout = 45 * time.Second
	}
	if options.SizeCacheTTL <= 0 {
		options.SizeCacheTTL = defaultSizeCacheTTL
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	manager := &Manager{
		servicesDir:        servicesDir,
		managedRoots:       roots,
		protected:          protected,
		stateDir:           stateDir,
		retiredDir:         retiredDir,
		retiredDeleteDir:   retiredDeleteDir,
		control:            options.Control,
		audit:              options.Audit,
		ingress:            options.Ingress,
		actionTimeout:      options.ActionTimeout,
		sizeTimeout:        options.SizeTimeout,
		sizeCacheTTL:       options.SizeCacheTTL,
		now:                options.Now,
		hardenPerms:        hardenPerms,
		locks:              make(map[string]*sync.Mutex),
		sizeCache:          make(map[string]sizeCacheEntry),
		activeSizeCache:    make(map[string]sizeCacheEntry),
		activeScans:        make(map[string]struct{}),
		activeSizeTimeout:  defaultActiveSizeTimeout,
		activeSizeCacheTTL: defaultActiveSizeCacheTTL,
		sizeContext:        context.Background(),
	}
	if err := manager.recoverInterruptedRetiredDeletes(); err != nil {
		return nil, fmt.Errorf("recover retired deletion state: %w", err)
	}
	return manager, nil
}

func prepareDirectory(path string, harden bool) error {
	if harden {
		return ensureSecureDirectory(path)
	}
	return os.MkdirAll(path, 0o700)
}

func (m *Manager) prepareSecureDirectory(path string) error {
	return prepareDirectory(path, m.hardenPerms)
}

func (m *Manager) secureDirectory(path string) error {
	if !m.hardenPerms {
		return os.Chmod(path, 0o700)
	}
	return secureDirectory(path)
}

func (m *Manager) StartSizeWorker(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.activeSizeMu.Lock()
	m.sizeContext = ctx
	m.activeSizeMu.Unlock()
}

func (m *Manager) Info(ctx context.Context, id string, refreshSize bool) (Info, error) {
	item, manifestPath, err := m.loadManifest(id)
	if err != nil {
		return Info{}, err
	}
	if item.Management == nil {
		return Info{}, newError("management_not_configured", "该服务没有声明项目目录管理信息", nil)
	}

	inspection := m.inspectDirectory(item.Management.Directory)
	root := m.matchManagedRoot(inspection.Clean)
	protected := m.isProtected(item.Control.Service)
	operation, err := m.loadOperation(item.ID)
	if err != nil {
		return Info{}, err
	}
	if message := validateOperationSnapshot(operation, item, inspection, manifestPath); message != "" {
		return Info{}, newError("operation_conflict", message, nil)
	}
	uninstall := UninstallInfo{
		Declared: item.Management.Uninstall != nil && item.Management.Uninstall.Mode == "quarantine",
	}
	if item.Management.Uninstall != nil {
		uninstall.Mode = item.Management.Uninstall.Mode
	}
	uninstall.Available, uninstall.Reason, _ = m.uninstallAvailability(
		ctx,
		item,
		inspection,
		root,
		protected,
		operation,
	)

	info := Info{
		ID:                   item.ID,
		Directory:            inspection.Clean,
		DirectoryExists:      inspection.Exists,
		DirectoryIsDirectory: inspection.IsDirectory,
		LastModified:         inspection.LastModified,
		Size:                 m.activeDirectorySize(inspection, refreshSize),
		ManagedRoot:          root,
		QuarantineRoot:       inspection.QuarantineRoot,
		Target:               item.Control.Service,
		Protected:            protected,
		Logs:                 LogsInfo{Declared: item.Management.Logs != nil},
		Uninstall:            uninstall,
	}
	if operation != nil {
		info.Operation = operation.view()
	}
	return info, nil
}

func (m *Manager) activeDirectorySize(inspection directoryInspection, refresh bool) SizeInfo {
	if inspection.Problem != "" || !inspection.Exists || !inspection.IsDirectory || inspection.ReparsePoint {
		return SizeInfo{Status: "unavailable"}
	}
	key := strings.ToLower(inspection.Clean)
	now := m.now()

	m.activeSizeMu.Lock()
	cached, hasCache := m.activeSizeCache[key]
	if !refresh && hasCache && now.Sub(cached.ScannedAt) < m.activeSizeCacheTTL {
		m.activeSizeMu.Unlock()
		return sizeInfoFromCache(cached)
	}
	if _, scanning := m.activeScans[key]; scanning {
		m.activeSizeMu.Unlock()
		return scanningSizeInfo(cached, hasCache)
	}
	baseContext := m.sizeContext
	if baseContext == nil {
		baseContext = context.Background()
	}
	m.activeScans[key] = struct{}{}
	m.activeSizeMu.Unlock()

	go m.scanActiveDirectory(key, inspection.Clean, baseContext)
	return scanningSizeInfo(cached, hasCache)
}

func (m *Manager) scanActiveDirectory(key, path string, baseContext context.Context) {
	scanContext, cancel := context.WithTimeout(baseContext, m.activeSizeTimeout)
	defer cancel()

	scan := m.scanSize
	if scan == nil {
		scan = scanDirectorySize
	}
	bytes, err := scan(scanContext, path)
	entry := sizeCacheEntry{ScannedAt: m.now().UTC()}
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(scanContext.Err(), context.DeadlineExceeded):
		entry.Status = "timeout"
		entry.Error = "目录扫描超过 5 分钟"
	case err != nil:
		entry.Status = "unavailable"
		entry.Error = err.Error()
	default:
		entry.Status = "available"
		entry.Bytes = &bytes
	}

	m.activeSizeMu.Lock()
	m.activeSizeCache[key] = entry
	delete(m.activeScans, key)
	m.activeSizeMu.Unlock()
}

func sizeInfoFromCache(entry sizeCacheEntry) SizeInfo {
	return SizeInfo{
		Status:    entry.Status,
		Bytes:     cloneInt64(entry.Bytes),
		ScannedAt: timePointer(entry.ScannedAt),
		Error:     entry.Error,
	}
}

func scanningSizeInfo(entry sizeCacheEntry, hasCache bool) SizeInfo {
	if !hasCache {
		return SizeInfo{Status: "scanning"}
	}
	return SizeInfo{
		Status:    "scanning",
		Bytes:     cloneInt64(entry.Bytes),
		ScannedAt: timePointer(entry.ScannedAt),
	}
}

func (m *Manager) uninstallAvailability(
	ctx context.Context,
	item manifest.Manifest,
	inspection directoryInspection,
	root string,
	protected bool,
	operation *operationRecord,
) (bool, string, bool) {
	switch {
	case !item.Control.ServiceAvailable:
		return false, "当前平台没有声明可用的服务控制目标", false
	case inspection.Problem != "":
		return false, inspection.Problem, false
	case root == "":
		return false, "项目目录不在 -managed-roots 允许范围内", false
	case inspection.QuarantineRoot == "" || !m.sameVolume(inspection.Clean, inspection.QuarantineRoot):
		return false, "项目目录与隔离区不在同一磁盘卷", false
	case protected:
		return false, "该服务受保护，不能从面板卸载", false
	case item.Management == nil || item.Management.Uninstall == nil:
		return false, "清单未声明 uninstall 策略", false
	case item.Management.Uninstall.Mode != "quarantine":
		return false, "清单的卸载策略不是 quarantine", false
	}

	if operation != nil {
		switch operation.State {
		case OperationNeedsAttention:
			return false, "上次卸载需要人工检查，面板不会继续自动操作", true
		case OperationCompleted:
			return false, "该服务已经完成卸载", false
		}
	}

	if operation == nil {
		if !inspection.Exists {
			return false, "项目目录不存在", false
		}
		if !inspection.IsDirectory {
			return false, "项目路径不是目录", false
		}
		if inspection.ReparsePoint {
			return false, "项目目录或其上级包含符号链接、junction 或其他重解析点", false
		}
		available, reason := availableServiceState(m.control.Status(ctx, item.Control.Service), false)
		return available, reason, false
	}

	originalExists, err := pathIsDirectory(inspection.Clean)
	if err != nil {
		return false, fmt.Sprintf("无法检查项目目录：%v", err), false
	}
	quarantineExists, err := pathIsDirectory(operation.QuarantinePath)
	if err != nil {
		return false, fmt.Sprintf("无法检查隔离目录：%v", err), false
	}
	switch {
	case originalExists && quarantineExists:
		return false, "项目目录同时出现在原位置和隔离区，请人工检查", true
	case !originalExists && !quarantineExists:
		return false, "项目目录和隔离目录都不存在，请人工检查", true
	}

	status := m.control.Status(ctx, item.Control.Service)
	if originalExists {
		if inspection.ReparsePoint {
			return false, "项目目录或其上级包含符号链接、junction 或其他重解析点", false
		}
		if stepStatus(operation, StepMove) == StepSucceeded {
			return false, "操作记录显示目录已移动，但原目录仍然存在，请人工检查", true
		}
		if stepStatus(operation, StepDelete) == StepSucceeded {
			return false, "操作记录显示服务已注销，但项目目录仍在原位置，请人工检查", true
		}
		available, reason := availableServiceState(status, false)
		return available, reason, false
	}

	if problem := m.quarantinePathProblem(operation); problem != "" {
		return false, problem, true
	}
	if status.Missing {
		if stepStatus(operation, StepMove) != StepSucceeded &&
			stepStatus(operation, StepDelete) != StepSucceeded {
			return false, "Windows 服务已不存在，但操作记录不足以安全续跑", true
		}
		return true, "", false
	}
	available, reason := availableServiceState(status, true)
	return available, reason, false
}

func availableServiceState(status control.Status, allowMissing bool) (bool, string) {
	if status.Missing {
		if allowMissing {
			return true, ""
		}
		return false, "Windows 服务不存在"
	}
	if !status.Available || status.State == "unavailable" || status.State == "unknown" {
		reason := status.Error
		if reason == "" {
			reason = "Windows 服务不存在或无法查询"
		}
		return false, reason
	}
	switch status.State {
	case "running", "stopped", "paused":
		return true, ""
	default:
		return false, "服务正在启动、停止或恢复，请稍后再试"
	}
}

func (m *Manager) quarantinePathProblem(record *operationRecord) string {
	if record == nil {
		return "缺少卸载操作记录"
	}
	clean, problem := cleanLocalPath(record.QuarantinePath, false)
	if problem != "" {
		return "隔离目录路径不安全：" + problem
	}
	expectedRoot := m.expectedQuarantineRoot(record.Directory)
	if expectedRoot == "" || !strings.EqualFold(filepath.Dir(clean), expectedRoot) {
		return "隔离目录不在项目所在卷的 _superwisdom-retired 下"
	}
	if !strings.HasPrefix(strings.ToLower(filepath.Base(clean)), strings.ToLower(record.ID)+"-") {
		return "隔离目录名称与服务 ID 不匹配"
	}
	if reparse, err := pathHasReparsePoint(expectedRoot); err != nil {
		return fmt.Sprintf("无法检查隔离区重解析点：%v", err)
	} else if reparse {
		return "隔离区或其上级包含符号链接、junction 或其他重解析点"
	}
	return ""
}

func (m *Manager) loadManifest(id string) (manifest.Manifest, string, error) {
	if !safeID(id) {
		return manifest.Manifest{}, "", newError("service_not_found", "没有找到该服务", nil)
	}
	loaded := registry.LoadDir(m.servicesDir)
	for _, service := range loaded.Services {
		if strings.EqualFold(service.Manifest.ID, id) {
			return service.Manifest, filepath.Join(m.servicesDir, service.File), nil
		}
	}
	return manifest.Manifest{}, "", newError("service_not_found", "没有找到该服务", nil)
}

func (m *Manager) matchManagedRoot(directory string) string {
	for _, root := range m.managedRoots {
		if pathWithin(directory, root) {
			return root
		}
	}
	return ""
}

func (m *Manager) isProtected(target string) bool {
	_, ok := m.protected[strings.ToLower(strings.TrimSpace(target))]
	return ok
}

func (m *Manager) directorySize(ctx context.Context, inspection directoryInspection) SizeInfo {
	if inspection.Problem != "" || !inspection.Exists || !inspection.IsDirectory || inspection.ReparsePoint {
		return SizeInfo{Status: "unavailable"}
	}
	key := strings.ToLower(inspection.Clean)
	now := m.now()

	m.sizeMu.Lock()
	if cached, ok := m.sizeCache[key]; ok && now.Sub(cached.ScannedAt) < m.sizeCacheTTL {
		m.sizeMu.Unlock()
		return SizeInfo{
			Status:    cached.Status,
			Bytes:     cloneInt64(cached.Bytes),
			ScannedAt: timePointer(cached.ScannedAt),
			Error:     cached.Error,
		}
	}
	m.sizeMu.Unlock()

	scanCtx, cancel := context.WithTimeout(ctx, m.sizeTimeout)
	defer cancel()
	scan := m.scanSize
	if scan == nil {
		scan = scanDirectorySize
	}
	bytes, err := scan(scanCtx, inspection.Clean)
	entry := sizeCacheEntry{ScannedAt: now}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(scanCtx.Err(), context.DeadlineExceeded) {
		entry.Status = "timeout"
		entry.Error = "目录较大，3 秒内未完成扫描"
	} else if err != nil {
		entry.Status = "unavailable"
		entry.Error = err.Error()
	} else {
		entry.Status = "available"
		entry.Bytes = &bytes
	}

	m.sizeMu.Lock()
	m.sizeCache[key] = entry
	m.sizeMu.Unlock()
	return SizeInfo{
		Status:    entry.Status,
		Bytes:     cloneInt64(entry.Bytes),
		ScannedAt: timePointer(entry.ScannedAt),
		Error:     entry.Error,
	}
}

func scanDirectorySize(ctx context.Context, root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if path != root && entryIsReparsePoint(path) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

func (m *Manager) inspectDirectory(raw string) directoryInspection {
	result := directoryInspection{Clean: strings.TrimSpace(raw)}
	if result.Clean == "" {
		result.Problem = "清单没有提供项目目录"
		return result
	}
	clean, problem := cleanLocalPath(result.Clean, false)
	if problem != "" {
		result.Problem = problem
		return result
	}
	result.Clean = clean
	result.Volume = filepath.VolumeName(clean)
	result.QuarantineRoot = m.expectedQuarantineRoot(clean)

	reparse, err := pathHasReparsePoint(clean)
	if err != nil {
		result.Problem = fmt.Sprintf("检查重解析点失败：%v", err)
		return result
	}
	result.ReparsePoint = reparse

	info, err := os.Stat(clean)
	switch {
	case err == nil:
		result.Exists = true
		result.IsDirectory = info.IsDir()
		modified := info.ModTime().UTC()
		result.LastModified = &modified
	case errors.Is(err, os.ErrNotExist):
	default:
		result.Problem = fmt.Sprintf("读取项目目录失败：%v", err)
	}
	return result
}

func (m *Manager) expectedQuarantineRoot(directory string) string {
	if m.quarantineRootFor != nil {
		return m.quarantineRootFor(directory)
	}
	return quarantineRoot(directory)
}

func absoluteDirectory(raw string, allowRoot bool) (string, error) {
	clean, problem := cleanLocalPath(raw, allowRoot)
	if problem != "" {
		return "", errors.New(problem)
	}
	return clean, nil
}

func cleanLocalPath(raw string, allowRoot bool) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "path is required"
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`) {
		return "", "must be an absolute local path, not a UNC or device path"
	}
	if !filepath.IsAbs(raw) {
		return "", "must be an absolute local path"
	}
	clean := filepath.Clean(raw)
	if problem := localPathProblem(clean, allowRoot); problem != "" {
		return "", problem
	}
	return clean, ""
}

func pathWithin(path, root string) bool {
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	if strings.EqualFold(path, root) {
		return false
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == "." || filepath.IsAbs(relative) {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func quarantineRoot(directory string) string {
	volume := filepath.VolumeName(directory)
	if volume == "" {
		return ""
	}
	return filepath.Join(volume+string(filepath.Separator), "_superwisdom-retired")
}

func sameVolume(left, right string) bool {
	leftVolume := filepath.VolumeName(left)
	rightVolume := filepath.VolumeName(right)
	return leftVolume != "" && strings.EqualFold(leftVolume, rightVolume)
}

func (m *Manager) sameVolume(left, right string) bool {
	if m.sameVolumeFor != nil {
		return m.sameVolumeFor(left, right)
	}
	return sameVolume(left, right)
}

func safeID(id string) bool {
	return id != "" && filepath.Base(id) == id && !strings.ContainsAny(id, `/\`)
}

func cloneInt64(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func timePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	copy := value
	return &copy
}
