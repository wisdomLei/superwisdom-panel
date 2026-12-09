package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/audit"
	"github.com/wisdomLei/superwisdom-panel/internal/auth"
	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/deploy"
	"github.com/wisdomLei/superwisdom-panel/internal/health"
	"github.com/wisdomLei/superwisdom-panel/internal/ingress"
	"github.com/wisdomLei/superwisdom-panel/internal/management"
	"github.com/wisdomLei/superwisdom-panel/internal/server"
	"github.com/wisdomLei/superwisdom-panel/internal/version"
)

type options struct {
	listen            string
	servicesDir       string
	controlEnabled    bool
	adminUser         string
	adminPasswordFile string
	auditPath         string
	healthTimeout     time.Duration
	allowRemoteHealth bool
	actionTimeout     time.Duration
	sessionTTL        time.Duration
	managedRoots      string
	protectedServices string
	uninstallStateDir string
	retiredDir        string
	retiredDeleteDir  string
	deployRoot        string
	winswExe          string
	deployStateDir    string
	nginxExe          string
	nginxPrefix       string
	nginxConf         string
	nginxSitesDir     string
	nginxCert         string
	nginxKey          string
	ingressDomain     string
	packageMaxBytes   int64
	releaseRetention  int
	showVersion       bool
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "superwisdom-panel:", err)
		os.Exit(1)
	}
}

func run() error {
	var cfg options
	flag.StringVar(&cfg.listen, "listen", "127.0.0.1:32684", "HTTP listen address; keep loopback behind nginx")
	flag.StringVar(&cfg.servicesDir, "services-dir", defaultServicesDir(), "directory containing <id>.json manifests")
	flag.BoolVar(&cfg.controlEnabled, "control", false, "enable authenticated Windows service actions")
	flag.StringVar(&cfg.adminUser, "admin-user", envOrDefault("SWP_ADMIN_USER", "admin"), "admin username")
	flag.StringVar(&cfg.adminPasswordFile, "admin-password-file", "", "file containing the admin password (prefer this over environment variables)")
	flag.StringVar(&cfg.auditPath, "audit", os.Getenv("SWP_AUDIT_LOG"), "append-only JSONL audit log; required when -control=true")
	flag.DurationVar(&cfg.healthTimeout, "health-timeout", 3*time.Second, "timeout for each health check")
	flag.BoolVar(&cfg.allowRemoteHealth, "allow-remote-health", false, "allow health checks to private-network addresses")
	flag.DurationVar(&cfg.actionTimeout, "action-timeout", 45*time.Second, "maximum time to wait for a Windows service action")
	flag.DurationVar(&cfg.sessionTTL, "session-ttl", 8*time.Hour, "admin session lifetime")
	flag.StringVar(&cfg.managedRoots, "managed-roots", envOrDefault("SWP_MANAGED_ROOTS", ""), "semicolon-separated local roots allowed for quarantine uninstall")
	flag.StringVar(&cfg.protectedServices, "protected-services", envOrDefault("SWP_PROTECTED_SERVICES", "SuperWisdom.Panel,SuperWisdom.Nginx"), "comma-separated Windows services that can never be uninstalled")
	flag.StringVar(&cfg.uninstallStateDir, "uninstall-state-dir", defaultUninstallStateDir(), "directory for persistent uninstall operation state")
	flag.StringVar(&cfg.retiredDir, "retired-dir", defaultRetiredDir(), "directory for archived manifests of uninstalled services")
	flag.StringVar(&cfg.retiredDeleteDir, "retired-delete-state-dir", defaultRetiredDeleteStateDir(), "directory for permanent deletion jobs of retired services")
	flag.StringVar(&cfg.deployRoot, "deploy-root", envOrDefault("SWP_DEPLOY_ROOT", ""), "root directory for SuperWisdom-managed deployments, for example D:\\SuperWisdomApps")
	flag.StringVar(&cfg.winswExe, "winsw-exe", envOrDefault("SWP_WINSW_EXE", ""), "fixed WinSW executable used to install managed Windows services")
	flag.StringVar(&cfg.deployStateDir, "deploy-state-dir", defaultDeployStateDir(), "directory for deployment jobs, tokens, and uploaded packages")
	flag.StringVar(&cfg.nginxExe, "nginx-exe", envOrDefault("SWP_NGINX_EXE", ""), "nginx executable used to validate and reload ingress sites")
	flag.StringVar(&cfg.nginxPrefix, "nginx-prefix", envOrDefault("SWP_NGINX_PREFIX", ""), "nginx -p prefix; defaults to the directory of -nginx-exe")
	flag.StringVar(&cfg.nginxConf, "nginx-conf", envOrDefault("SWP_NGINX_CONF", ""), "nginx main configuration file that must include -nginx-sites-dir")
	flag.StringVar(&cfg.nginxSitesDir, "nginx-sites-dir", envOrDefault("SWP_NGINX_SITES_DIR", ""), "directory SuperWisdom owns for generated site files")
	flag.StringVar(&cfg.nginxCert, "nginx-cert", envOrDefault("SWP_NGINX_CERT", ""), "TLS certificate used by SuperWisdom-managed sites")
	flag.StringVar(&cfg.nginxKey, "nginx-key", envOrDefault("SWP_NGINX_KEY", ""), "TLS private key used by SuperWisdom-managed sites")
	flag.StringVar(&cfg.ingressDomain, "ingress-domain", envOrDefault("SWP_INGRESS_DOMAIN", ""), "DNS zone for SuperWisdom-managed ingress sites, for example panel.example.com")
	flag.Int64Var(&cfg.packageMaxBytes, "package-max-bytes", deploy.DefaultPackageMaxBytes, "maximum uploaded release package size in bytes")
	flag.IntVar(&cfg.releaseRetention, "release-retention", deploy.DefaultReleaseRetention, "total number of program versions to keep, including the active release")
	flag.BoolVar(&cfg.showVersion, "version", false, "print version and exit")
	flag.Parse()

	if cfg.showVersion {
		fmt.Printf("superwisdom-panel %s (commit %s, built %s)\n", version.Version, version.Commit, version.BuildDate)
		return nil
	}
	if cfg.healthTimeout <= 0 || cfg.healthTimeout > time.Minute {
		return errors.New("health-timeout must be between 1s and 1m")
	}
	if cfg.actionTimeout <= 0 || cfg.actionTimeout > 5*time.Minute {
		return errors.New("action-timeout must be between 1s and 5m")
	}
	if cfg.packageMaxBytes < 1<<20 || cfg.packageMaxBytes > 2<<30 {
		return errors.New("package-max-bytes must be between 1 MiB and 2 GiB")
	}
	if cfg.releaseRetention < 1 || cfg.releaseRetention > 20 {
		return errors.New("release-retention must be between 1 and 20")
	}

	password, err := loadPassword(cfg.adminPasswordFile)
	if err != nil {
		return err
	}
	if cfg.controlEnabled && password == "" {
		return errors.New("control is enabled but no admin password was provided (set SWP_ADMIN_PASSWORD or -admin-password-file)")
	}
	if cfg.controlEnabled && strings.TrimSpace(cfg.auditPath) == "" {
		cfg.auditPath = defaultAuditPath()
	}
	if cfg.controlEnabled && cfg.auditPath == "" {
		return errors.New("control is enabled but no audit path was provided")
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	if cfg.controlEnabled && !isLoopbackListen(cfg.listen) {
		logger.Warn("control is enabled while listening beyond loopback; use nginx or a firewall to restrict access",
			"listen", cfg.listen)
	}

	auditLogger, err := audit.Open(cfg.auditPath)
	if err != nil {
		return err
	}
	defer auditLogger.Close()

	manager := control.NewManager()
	var ingressService ingress.Service
	if ingressConfigured(cfg) {
		if !cfg.controlEnabled {
			return errors.New("nginx ingress management requires -control=true")
		}
		if problem := missingIngressOption(cfg); problem != "" {
			return fmt.Errorf("nginx ingress management requires %s", problem)
		}
		ingressManager, err := ingress.New(ingress.Options{
			Executable:  cfg.nginxExe,
			Prefix:      cfg.nginxPrefix,
			MainConfig:  cfg.nginxConf,
			SitesDir:    cfg.nginxSitesDir,
			Certificate: cfg.nginxCert,
			PrivateKey:  cfg.nginxKey,
			Domain:      cfg.ingressDomain,
			Timeout:     cfg.actionTimeout,
		})
		if err != nil {
			return fmt.Errorf("initialize nginx ingress: %w", err)
		}
		ingressService = ingressManager
	}
	var managementService management.Service
	var managementManager *management.Manager
	if cfg.controlEnabled {
		managementManager, err = management.New(management.Options{
			ServicesDir:       cfg.servicesDir,
			ManagedRoots:      splitList(cfg.managedRoots, ";"),
			ProtectedServices: splitList(cfg.protectedServices, ","),
			StateDir:          cfg.uninstallStateDir,
			RetiredDir:        cfg.retiredDir,
			RetiredDeleteDir:  cfg.retiredDeleteDir,
			Control:           manager,
			Audit:             auditLogger,
			Ingress:           ingressService,
			ActionTimeout:     cfg.actionTimeout,
		})
		if err != nil {
			return fmt.Errorf("initialize quarantine management: %w", err)
		}
		managementService = managementManager
	}
	catalog := server.NewCatalog(server.CatalogOptions{
		ServicesDir:    cfg.servicesDir,
		ControlEnabled: cfg.controlEnabled,
		ActionTimeout:  cfg.actionTimeout,
		Checker:        health.New(cfg.healthTimeout, cfg.allowRemoteHealth),
		Manager:        manager,
	})
	var deploymentManager *deploy.Manager
	deployConfigured := strings.TrimSpace(cfg.deployRoot) != "" || strings.TrimSpace(cfg.winswExe) != ""
	if deployConfigured {
		if !cfg.controlEnabled {
			return errors.New("deployment requires -control=true")
		}
		if strings.TrimSpace(cfg.deployRoot) == "" || strings.TrimSpace(cfg.winswExe) == "" {
			return errors.New("deployment requires both -deploy-root and -winsw-exe")
		}
		manager, err := deploy.New(deploy.Options{
			ServicesDir:       cfg.servicesDir,
			DeployRoot:        cfg.deployRoot,
			ManagedRoots:      splitList(cfg.managedRoots, ";"),
			ProtectedServices: splitList(cfg.protectedServices, ","),
			WinSWExe:          cfg.winswExe,
			StateDir:          cfg.deployStateDir,
			Control:           manager,
			Audit:             auditLogger,
			Ingress:           ingressService,
			IngressDomain:     cfg.ingressDomain,
			PackageMaxBytes:   cfg.packageMaxBytes,
			ReleaseRetention:  cfg.releaseRetention,
			ServiceTimeout:    cfg.actionTimeout,
		})
		if err != nil {
			return fmt.Errorf("initialize deployment manager: %w", err)
		}
		manager.SetInvalidate(catalog.Invalidate)
		deploymentManager = manager
	}
	authManager := auth.New(cfg.adminUser, password, cfg.sessionTTL)
	app, err := server.New(server.Options{
		Catalog:    catalog,
		Auth:       authManager,
		Audit:      auditLogger,
		Management: managementService,
		Deployment: deploymentManager,
		Logger:     logger,
	})
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              cfg.listen,
		Handler:           app,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      cfg.actionTimeout + 30*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}

	listener, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.listen, err)
	}
	logger.Info("SuperWisdom panel started",
		"listen", cfg.listen,
		"services_dir", cfg.servicesDir,
		"control_enabled", cfg.controlEnabled,
		"windows_scm_available", manager.Available(),
		"audit_enabled", auditLogger.Enabled(),
		"management_enabled", managementService != nil,
		"deployment_enabled", deploymentManager != nil,
		"ingress_enabled", ingressService != nil,
		"ingress_domain", cfg.ingressDomain,
		"nginx_sites_dir", cfg.nginxSitesDir,
		"deploy_root", cfg.deployRoot,
		"managed_roots", strings.Join(splitList(cfg.managedRoots, ";"), ";"),
		"uninstall_state_dir", cfg.uninstallStateDir,
		"retired_dir", cfg.retiredDir,
		"retired_delete_state_dir", cfg.retiredDeleteDir,
		"version", version.Version,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if managementManager != nil {
		managementManager.StartSizeWorker(ctx)
		managementManager.StartRetentionWorker(ctx, 0)
	}

	serveErr := make(chan error, 1)
	go func() {
		err := httpServer.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
			return
		}
		serveErr <- nil
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown requested")
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("HTTP server: %w", err)
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}

func loadPassword(path string) (string, error) {
	if strings.TrimSpace(path) != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read admin password file: %w", err)
		}
		if len(data) > 4096 {
			return "", errors.New("admin password file is unexpectedly large")
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	}
	return os.Getenv("SWP_ADMIN_PASSWORD"), nil
}

func defaultServicesDir() string {
	if value := strings.TrimSpace(os.Getenv("SWP_SERVICES_DIR")); value != "" {
		return value
	}
	if runtime.GOOS == "windows" {
		programData := strings.TrimSpace(os.Getenv("ProgramData"))
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return filepath.Join(programData, "SuperWisdom", "services.d")
	}
	return filepath.Join(".", "data", "services.d")
}

func defaultAuditPath() string {
	if runtime.GOOS != "windows" {
		return filepath.Join(".", "data", "audit", "actions.jsonl")
	}
	programData := strings.TrimSpace(os.Getenv("ProgramData"))
	if programData == "" {
		programData = `C:\ProgramData`
	}
	return filepath.Join(programData, "SuperWisdom", "audit", "actions.jsonl")
}

func defaultUninstallStateDir() string {
	return filepath.Join(defaultSuperWisdomDataDir(), "state", "uninstall.d")
}

func defaultRetiredDir() string {
	return filepath.Join(defaultSuperWisdomDataDir(), "retired.d")
}

func defaultRetiredDeleteStateDir() string {
	return filepath.Join(defaultSuperWisdomDataDir(), "state", "retired-delete.d")
}

func defaultDeployStateDir() string {
	return filepath.Join(defaultSuperWisdomDataDir(), "state", "deploy.d")
}

func defaultSuperWisdomDataDir() string {
	if runtime.GOOS != "windows" {
		return filepath.Join(".", "data")
	}
	programData := strings.TrimSpace(os.Getenv("ProgramData"))
	if programData == "" {
		programData = `C:\ProgramData`
	}
	return filepath.Join(programData, "SuperWisdom")
}

func ingressConfigured(cfg options) bool {
	for _, value := range []string{
		cfg.nginxExe, cfg.nginxPrefix, cfg.nginxConf,
		cfg.nginxSitesDir, cfg.nginxCert, cfg.nginxKey,
		cfg.ingressDomain,
	} {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func missingIngressOption(cfg options) string {
	required := []struct {
		name  string
		value string
	}{
		{"-nginx-exe", cfg.nginxExe},
		{"-nginx-conf", cfg.nginxConf},
		{"-nginx-sites-dir", cfg.nginxSitesDir},
		{"-nginx-cert", cfg.nginxCert},
		{"-nginx-key", cfg.nginxKey},
		{"-ingress-domain", cfg.ingressDomain},
	}
	var missing []string
	for _, item := range required {
		if strings.TrimSpace(item.value) == "" {
			missing = append(missing, item.name)
		}
	}
	return strings.Join(missing, ", ")
}

func splitList(raw, separator string) []string {
	parts := strings.Split(raw, separator)
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		value := strings.Trim(strings.TrimSpace(part), `"`)
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}

func envOrDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func isLoopbackListen(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
