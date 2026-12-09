// Package ingress manages the nginx site files that expose SuperWisdom services on
// https://<host>.<domain>. SuperWisdom only writes files inside its own sites
// directory; the main nginx configuration include remains a manual prerequisite.
package ingress

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	markerPrefix           = "# Managed by SuperWisdom panel; service id: "
	defaultCommandTimeout  = 30 * time.Second
	serviceIDPatternString = `^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`
)

var (
	serviceIDPattern = regexp.MustCompile(serviceIDPatternString)
	domainPattern    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
)

// Site is one SuperWisdom-managed HTTPS endpoint.
type Site struct {
	ServiceID string
	Host      string
	Upstream  string
}

// Change records what Apply or Remove did so it can be undone. It is persisted
// with the deployment or uninstall operation.
type Change struct {
	ServiceID      string `json:"serviceId"`
	Path           string `json:"path"`
	Host           string `json:"host,omitempty"`
	Upstream       string `json:"upstream,omitempty"`
	Previous       []byte `json:"previous,omitempty"`
	PreviousExists bool   `json:"previousExists"`
	Changed        bool   `json:"changed"`
}

// Service is the ingress surface used by deployment and uninstall.
type Service interface {
	Validate(ctx context.Context, site Site) error
	Apply(ctx context.Context, site Site) (Change, error)
	Restore(ctx context.Context, change Change) error
	Remove(ctx context.Context, serviceID string) (Change, error)
	Example(site Site) string
}

// Options configures the nginx site manager.
type Options struct {
	Executable  string
	Prefix      string
	MainConfig  string
	SitesDir    string
	Certificate string
	PrivateKey  string
	Domain      string
	Timeout     time.Duration
}

// Manager writes SuperWisdom-owned site files and reloads nginx after every change.
type Manager struct {
	executable  string
	prefix      string
	mainConfig  string
	sitesDir    string
	certificate string
	privateKey  string
	domain      string
	hostPattern *regexp.Regexp
	timeout     time.Duration
	runCommand  func(context.Context, string, string, ...string) ([]byte, error)
}

// New validates the nginx layout. SuperWisdom never edits the main configuration; the
// include of SitesDir must already be present.
func New(options Options) (*Manager, error) {
	executable, err := absoluteLocalFile(options.Executable, "nginx executable")
	if err != nil {
		return nil, err
	}
	mainConfig, err := absoluteLocalFile(options.MainConfig, "nginx main configuration")
	if err != nil {
		return nil, err
	}
	certificate, err := absoluteLocalFile(options.Certificate, "TLS certificate")
	if err != nil {
		return nil, err
	}
	privateKey, err := absoluteLocalFile(options.PrivateKey, "TLS private key")
	if err != nil {
		return nil, err
	}
	sitesDir, err := absoluteLocalDirectory(options.SitesDir, "nginx sites directory")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(sitesDir, 0o755); err != nil {
		return nil, fmt.Errorf("create nginx sites directory: %w", err)
	}
	if reparse, err := pathHasReparsePoint(sitesDir); err != nil {
		return nil, fmt.Errorf("inspect nginx sites directory: %w", err)
	} else if reparse {
		return nil, errors.New("nginx sites directory must not contain a reparse point")
	}

	prefix := strings.TrimSpace(options.Prefix)
	if prefix == "" {
		prefix = filepath.Dir(executable) + string(filepath.Separator)
	}
	prefix, err = absoluteLocalDirectory(prefix, "nginx prefix")
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if info, err := os.Stat(prefix); err != nil {
		return nil, fmt.Errorf("inspect nginx prefix: %w", err)
	} else if !info.IsDir() {
		return nil, errors.New("nginx prefix is not a directory")
	}
	if options.Timeout <= 0 {
		options.Timeout = defaultCommandTimeout
	}
	domain := strings.ToLower(strings.TrimSpace(options.Domain))
	if !domainPattern.MatchString(domain) {
		return nil, errors.New("ingress domain must be a lowercase DNS name such as panel.example.com")
	}

	manager := &Manager{
		executable:  executable,
		prefix:      prefix,
		mainConfig:  mainConfig,
		sitesDir:    sitesDir,
		certificate: certificate,
		privateKey:  privateKey,
		domain:      domain,
		hostPattern: regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.` + regexp.QuoteMeta(domain) + `$`),
		timeout:     options.Timeout,
		runCommand:  runExternalCommand,
	}
	if err := manager.checkInclude(); err != nil {
		return nil, err
	}
	return manager, nil
}

func (m *Manager) Example(site Site) string {
	return fmt.Sprintf(`%s
server {
    listen 80;
    server_name %s;
    return 308 https://$host$request_uri;
}

server {
    listen 443 ssl;
    server_name %s;

    ssl_certificate     %s;
    ssl_certificate_key %s;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_session_cache   shared:superwisdom_ingress:10m;
    ssl_session_timeout 1d;

    server_tokens off;

    location / {
        proxy_pass http://%s;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_connect_timeout 60s;
        proxy_send_timeout 3600s;
        proxy_read_timeout 3600s;
    }
}
`, markerFor(site.ServiceID), site.Host, site.Host,
		nginxPath(m.certificate), nginxPath(m.privateKey), site.Upstream)
}

// Validate checks everything that can be checked without touching nginx state.
func (m *Manager) Validate(_ context.Context, site Site) error {
	if err := m.validateSite(site); err != nil {
		return err
	}
	if err := m.checkCertificate(site.Host); err != nil {
		return err
	}
	return m.checkHostConflict(site)
}

// Apply writes the site file and reloads nginx. Any failure restores the
// previous file, so a failed deployment never leaves a half-applied site.
func (m *Manager) Apply(ctx context.Context, site Site) (Change, error) {
	if err := m.Validate(ctx, site); err != nil {
		return Change{}, err
	}
	path := m.sitePath(site.ServiceID)
	previous, exists, err := readFileIfExists(path)
	if err != nil {
		return Change{}, fmt.Errorf("read current nginx site: %w", err)
	}
	if exists {
		id, ok := markerID(previous)
		if !ok || id != site.ServiceID {
			return Change{}, fmt.Errorf("nginx site %s is not managed by SuperWisdom; refusing to overwrite", path)
		}
	}
	change := Change{
		ServiceID:      site.ServiceID,
		Path:           path,
		Host:           site.Host,
		Upstream:       site.Upstream,
		Previous:       previous,
		PreviousExists: exists,
	}
	content := []byte(m.Example(site))
	if exists && bytes.Equal(previous, content) {
		return change, nil
	}
	if err := writeFileAtomic(path, content, 0o644); err != nil {
		return Change{}, fmt.Errorf("write nginx site: %w", err)
	}
	change.Changed = true
	if err := m.activate(ctx); err != nil {
		restoreErr := m.restoreFile(ctx, change)
		return Change{}, joinActivationError(err, restoreErr)
	}
	return change, nil
}

// Remove deletes a SuperWisdom-managed site. A missing file is not an error.
func (m *Manager) Remove(ctx context.Context, serviceID string) (Change, error) {
	if !serviceIDPattern.MatchString(strings.TrimSpace(serviceID)) {
		return Change{}, errors.New("invalid service id")
	}
	path := m.sitePath(serviceID)
	previous, exists, err := readFileIfExists(path)
	if err != nil {
		return Change{}, fmt.Errorf("read nginx site: %w", err)
	}
	if !exists {
		return Change{ServiceID: serviceID, Path: path}, nil
	}
	id, ok := markerID(previous)
	if !ok || id != serviceID {
		return Change{}, fmt.Errorf("nginx site %s is not managed by SuperWisdom; refusing to remove it", path)
	}
	change := Change{
		ServiceID:      serviceID,
		Path:           path,
		Previous:       previous,
		PreviousExists: true,
		Changed:        true,
	}
	if err := os.Remove(path); err != nil {
		return Change{}, fmt.Errorf("remove nginx site: %w", err)
	}
	if err := m.activate(ctx); err != nil {
		restoreErr := m.restoreFile(ctx, change)
		return Change{}, joinActivationError(err, restoreErr)
	}
	return change, nil
}

// Restore reverts a previously applied change.
func (m *Manager) Restore(ctx context.Context, change Change) error {
	if !change.Changed || strings.TrimSpace(change.Path) == "" {
		return nil
	}
	if !pathWithin(change.Path, m.sitesDir) {
		return errors.New("nginx site change refers to a path outside the SuperWisdom sites directory")
	}
	return m.restoreFile(ctx, change)
}

func (m *Manager) restoreFile(ctx context.Context, change Change) error {
	var writeErr error
	if change.PreviousExists {
		writeErr = writeFileAtomic(change.Path, change.Previous, 0o644)
	} else {
		writeErr = os.Remove(change.Path)
		if errors.Is(writeErr, fs.ErrNotExist) {
			writeErr = nil
		}
	}
	if writeErr != nil {
		return fmt.Errorf("restore nginx site file: %w", writeErr)
	}
	return m.activate(ctx)
}

func (m *Manager) activate(ctx context.Context) error {
	if err := m.test(ctx); err != nil {
		return err
	}
	return m.reload(ctx)
}

func (m *Manager) test(ctx context.Context) error {
	commandCtx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	output, err := m.runCommand(
		commandCtx,
		m.executable,
		"",
		"-p", m.prefix,
		"-c", m.mainConfig,
		"-t",
	)
	if err != nil {
		return fmt.Errorf("nginx -t failed: %w", err)
	}
	if text := strings.TrimSpace(string(output)); strings.Contains(strings.ToLower(text), "[emerg]") {
		return fmt.Errorf("nginx -t reported an emergency: %s", text)
	}
	return nil
}

func (m *Manager) reload(ctx context.Context) error {
	commandCtx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	if _, err := m.runCommand(
		commandCtx,
		m.executable,
		"",
		"-p", m.prefix,
		"-c", m.mainConfig,
		"-s", "reload",
	); err != nil {
		return fmt.Errorf("nginx reload failed: %w", err)
	}
	return nil
}

func (m *Manager) validateSite(site Site) error {
	if !serviceIDPattern.MatchString(site.ServiceID) {
		return errors.New("invalid service id")
	}
	if !m.hostPattern.MatchString(strings.ToLower(strings.TrimSpace(site.Host))) {
		return fmt.Errorf("ingress host must be a single-label *.%s name", m.domain)
	}
	host, port, err := net.SplitHostPort(site.Upstream)
	if err != nil || host != "127.0.0.1" {
		return errors.New("ingress upstream must use 127.0.0.1:<port>")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return errors.New("ingress upstream port must be between 1 and 65535")
	}
	return nil
}

func (m *Manager) checkCertificate(host string) error {
	data, err := os.ReadFile(m.certificate)
	if err != nil {
		return fmt.Errorf("read TLS certificate: %w", err)
	}
	certificates, err := parseCertificates(data)
	if err != nil {
		return err
	}
	if len(certificates) == 0 {
		return errors.New("TLS certificate file contains no certificates")
	}
	for _, certificate := range certificates {
		if certificate.VerifyHostname(strings.ToLower(strings.TrimSpace(host))) == nil {
			return nil
		}
	}
	return fmt.Errorf("TLS certificate does not cover %s", host)
}

func parseCertificates(data []byte) ([]*x509.Certificate, error) {
	var certificates []*x509.Certificate
	remaining := data
	for {
		block, rest := pem.Decode(remaining)
		if block == nil {
			break
		}
		remaining = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse TLS certificate: %w", err)
		}
		certificates = append(certificates, certificate)
	}
	return certificates, nil
}

func (m *Manager) checkInclude() error {
	data, err := os.ReadFile(m.mainConfig)
	if err != nil {
		return fmt.Errorf("read nginx main configuration: %w", err)
	}
	want := normalizeInclude(filepath.Join(m.sitesDir, "*.conf"))
	for _, include := range scanIncludes(data) {
		if normalizeInclude(include) == want {
			return nil
		}
	}
	return fmt.Errorf(
		"nginx main configuration does not include %s; add `include %s;` inside the http block",
		filepath.Join(m.sitesDir, "*.conf"),
		nginxPath(filepath.Join(m.sitesDir, "*.conf")),
	)
}

func (m *Manager) checkHostConflict(site Site) error {
	host := strings.ToLower(strings.TrimSpace(site.Host))
	ownPath := m.sitePath(site.ServiceID)
	files, err := m.conflictFiles()
	if err != nil {
		return err
	}
	for _, path := range files {
		if strings.EqualFold(filepath.Clean(path), filepath.Clean(ownPath)) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read nginx configuration %s: %w", path, err)
		}
		for _, name := range scanServerNames(data) {
			if strings.EqualFold(name, host) {
				return fmt.Errorf("ingress host %s is already declared by %s", host, path)
			}
		}
	}
	return nil
}

func (m *Manager) conflictFiles() ([]string, error) {
	seen := map[string]struct{}{}
	var files []string
	add := func(path string) {
		key := strings.ToLower(filepath.Clean(path))
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		files = append(files, path)
	}
	add(m.mainConfig)
	for _, directory := range []string{filepath.Dir(m.mainConfig), m.sitesDir} {
		entries, err := os.ReadDir(directory)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list nginx configuration directory: %w", err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".conf") {
				continue
			}
			path := filepath.Join(directory, entry.Name())
			if entryIsReparsePoint(path) {
				continue
			}
			add(path)
		}
	}
	sort.Strings(files)
	return files, nil
}

func (m *Manager) sitePath(serviceID string) string {
	return filepath.Join(m.sitesDir, strings.ToLower(serviceID)+".conf")
}

func markerFor(serviceID string) string {
	return markerPrefix + strings.ToLower(serviceID) + "."
}

func markerID(data []byte) (string, bool) {
	line := data
	if index := bytes.IndexByte(line, '\n'); index >= 0 {
		line = line[:index]
	}
	text := strings.TrimSpace(string(line))
	if !strings.HasPrefix(text, markerPrefix) {
		return "", false
	}
	id := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(text, markerPrefix)), ".")
	if !serviceIDPattern.MatchString(id) {
		return "", false
	}
	return id, true
}

func scanServerNames(data []byte) []string {
	var names []string
	for _, line := range strings.Split(string(data), "\n") {
		line = stripComment(line)
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "server_name" {
			continue
		}
		for _, field := range fields[1:] {
			name := strings.TrimSuffix(field, ";")
			if name == "" || name == "_" || strings.HasPrefix(name, "~") || strings.HasPrefix(name, "$") {
				continue
			}
			names = append(names, name)
		}
	}
	return names
}

func scanIncludes(data []byte) []string {
	var includes []string
	for _, line := range strings.Split(string(data), "\n") {
		line = stripComment(line)
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "include" {
			continue
		}
		includes = append(includes, strings.TrimSuffix(fields[1], ";"))
	}
	return includes
}

func stripComment(line string) string {
	if index := strings.IndexByte(line, '#'); index >= 0 {
		return line[:index]
	}
	return line
}

func normalizeInclude(path string) string {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
	return strings.ToLower(cleaned)
}

func nginxPath(path string) string {
	return filepath.ToSlash(filepath.Clean(path))
}

func readFileIfExists(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func joinActivationError(cause, restore error) error {
	if restore == nil {
		return cause
	}
	return fmt.Errorf("%w; restoring the previous nginx state also failed: %v", cause, restore)
}

func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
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

func absoluteLocalFile(raw, label string) (string, error) {
	path, err := absoluteLocalDirectory(raw, label)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s must be a regular file", label)
	}
	if reparse, err := pathHasReparsePoint(path); err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	} else if reparse {
		return "", fmt.Errorf("%s must not be a reparse point", label)
	}
	return path, nil
}

func absoluteLocalDirectory(raw, label string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%s is required", label)
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "//") {
		return "", fmt.Errorf("%s must be an absolute local path, not a UNC path", label)
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("%s must be an absolute local path", label)
	}
	return filepath.Clean(raw), nil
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

func (b *cappedBuffer) String() string {
	return b.buffer.String()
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
		return []byte(output.String()), fmt.Errorf("%s timed out: %w", filepath.Base(executable), ctx.Err())
	}
	if err != nil {
		message := strings.TrimSpace(output.String())
		if message == "" {
			return []byte(output.String()), fmt.Errorf("%s %s: %w", filepath.Base(executable), strings.Join(args, " "), err)
		}
		return []byte(output.String()), fmt.Errorf("%s %s: %w: %s", filepath.Base(executable), strings.Join(args, " "), err, message)
	}
	return []byte(output.String()), nil
}
