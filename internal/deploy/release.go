package deploy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"path"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

const (
	// ReleaseContractV1 is the original Windows-only deployment descriptor.
	ReleaseContractV1 = "superwisdom-deploy/v1"
	// ReleaseContractV2 adds platform-specific service declarations.
	ReleaseContractV2 = "superwisdom-deploy/v2"
	// ReleaseContract is kept for existing callers. New descriptors should use
	// ReleaseContractV2; ParseRelease accepts both versions.
	ReleaseContract        = ReleaseContractV1
	defaultBuildTimeout    = 10 * 60
	defaultServiceTimeout  = 60
	maxDataDirectories     = 16
	maxServiceEnvironment  = 64
	maxEnvironmentValue    = 4096
	reservedLogEnvironment = "SWP_LOG_DIR"
)

var (
	releaseIDPattern       = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`)
	releaseServicePattern  = regexp.MustCompile(`^SuperWisdom\.[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	releaseUnitPattern     = regexp.MustCompile(`^superwisdom-[a-z0-9][a-z0-9._-]{0,63}\.service$`)
	releaseVersionPattern  = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)
	releaseTagPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	ingressHostPattern     = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	environmentNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// Release is the standalone deployment contract. It intentionally does not
// extend the service manifest schema.
type Release struct {
	Contract    string       `json:"contract"`
	ID          string       `json:"id"`
	Version     string       `json:"version"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Homepage    string       `json:"homepage,omitempty"`
	Icon        string       `json:"icon,omitempty"`
	Tags        []string     `json:"tags,omitempty"`
	Health      string       `json:"health"`
	Build       *BuildSpec   `json:"build,omitempty"`
	Package     PackageSpec  `json:"package"`
	Service     ServiceSpec  `json:"service"`
	Data        DataSpec     `json:"data,omitempty"`
	Backup      BackupSpec   `json:"backup,omitempty"`
	Ingress     *IngressSpec `json:"ingress,omitempty"`

	// ServiceName is the service target resolved for the current platform. It
	// is never serialized; call Resolve before using it.
	ServiceName string `json:"-"`
	// ServiceAvailable reports whether this release declares a service target
	// for the current platform.
	ServiceAvailable bool `json:"-"`
	// ServiceResolved distinguishes an explicit Resolve call from an
	// unresolved release, so ServiceTarget can fall back safely.
	ServiceResolved bool `json:"-"`
}

type BuildSpec struct {
	Command          string   `json:"command"`
	Args             []string `json:"args,omitempty"`
	WorkingDirectory string   `json:"workingDirectory,omitempty"`
	TimeoutSeconds   int      `json:"timeoutSeconds,omitempty"`
}

type PackageSpec struct {
	Include []string `json:"include"`
}

type ServiceSpec struct {
	// Name is the v1 Windows service name. superwisdom-deploy/v2 rejects it in
	// favour of Windows.Name and Linux.Unit.
	Name                string            `json:"name,omitempty"`
	Entrypoint          string            `json:"entrypoint"`
	WorkingDirectory    string            `json:"workingDirectory,omitempty"`
	Environment         map[string]string `json:"environment,omitempty"`
	Arguments           []string          `json:"arguments,omitempty"`
	StartTimeoutSeconds int               `json:"startTimeoutSeconds,omitempty"`
	Windows             *WindowsService   `json:"windows,omitempty"`
	Linux               *LinuxService     `json:"linux,omitempty"`
}

// WindowsService declares the Windows service name used by a v2 release.
type WindowsService struct {
	Name string `json:"name"`
}

// LinuxService declares the systemd unit used by a v2 release.
type LinuxService struct {
	Unit string `json:"unit"`
}

type DataSpec struct {
	Directories []string `json:"directories,omitempty"`
}

type BackupSpec struct {
	Mode string `json:"mode,omitempty"`
	Keep int    `json:"keep,omitempty"`
}

type IngressSpec struct {
	Host     string `json:"host"`
	Upstream string `json:"upstream"`
}

type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type ValidationErrors []ValidationError

func (e ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return e.Field + ": " + e.Message
}

func (e ValidationErrors) Error() string {
	if len(e) == 0 {
		return ""
	}
	parts := make([]string, 0, len(e))
	for _, item := range e {
		parts = append(parts, item.Error())
	}
	return strings.Join(parts, "; ")
}

func ParseRelease(data []byte, source bool) (Release, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var item Release
	if err := decoder.Decode(&item); err != nil {
		return Release{}, fmt.Errorf("decode superwisdom.deploy.json: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return Release{}, errors.New("decode superwisdom.deploy.json: trailing JSON value")
		}
		return Release{}, fmt.Errorf("decode superwisdom.deploy.json: %w", err)
	}
	item.Normalize()
	if err := item.Validate(source); err != nil {
		return Release{}, err
	}
	item.Resolve(runtime.GOOS)
	return item, nil
}

func (r *Release) Normalize() {
	r.Contract = strings.TrimSpace(r.Contract)
	r.ID = strings.TrimSpace(r.ID)
	r.Version = strings.TrimSpace(r.Version)
	r.Name = strings.TrimSpace(r.Name)
	r.Description = strings.TrimSpace(r.Description)
	r.Homepage = strings.TrimSpace(r.Homepage)
	r.Icon = strings.TrimSpace(r.Icon)
	r.Health = strings.TrimSpace(r.Health)
	if r.Build != nil {
		r.Build.Command = strings.TrimSpace(r.Build.Command)
		r.Build.WorkingDirectory = normalizeRelative(r.Build.WorkingDirectory, true)
	}
	r.Service.Name = strings.TrimSpace(r.Service.Name)
	r.Service.Entrypoint = normalizeRelative(r.Service.Entrypoint, false)
	r.Service.WorkingDirectory = normalizeRelative(r.Service.WorkingDirectory, true)
	if r.Service.Windows != nil {
		r.Service.Windows.Name = strings.TrimSpace(r.Service.Windows.Name)
	}
	if r.Service.Linux != nil {
		r.Service.Linux.Unit = strings.TrimSpace(r.Service.Linux.Unit)
	}
	r.Backup.Mode = strings.ToLower(strings.TrimSpace(r.Backup.Mode))
	if r.Backup.Mode == "" {
		r.Backup.Mode = "none"
	}
	if r.Ingress != nil {
		r.Ingress.Host = strings.ToLower(strings.TrimSpace(r.Ingress.Host))
		r.Ingress.Upstream = strings.TrimSpace(r.Ingress.Upstream)
	}
	for index := range r.Tags {
		r.Tags[index] = strings.ToLower(strings.TrimSpace(r.Tags[index]))
	}
	for index := range r.Package.Include {
		r.Package.Include[index] = normalizeGlob(r.Package.Include[index])
	}
	for index := range r.Data.Directories {
		r.Data.Directories[index] = normalizeRelative(r.Data.Directories[index], false)
	}
}

func (r *Release) Validate(source bool) error {
	if r == nil {
		return ValidationErrors{{Message: "release is required"}}
	}
	var errs ValidationErrors
	switch r.Contract {
	case ReleaseContractV1, ReleaseContractV2:
	default:
		errs = append(errs, ValidationError{
			Field:   "contract",
			Message: "must be " + ReleaseContractV1 + " or " + ReleaseContractV2,
		})
	}
	if !releaseIDPattern.MatchString(r.ID) {
		errs = append(errs, ValidationError{
			Field:   "id",
			Message: "must match ^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$",
		})
	}
	if !releaseVersionPattern.MatchString(r.Version) {
		errs = append(errs, ValidationError{
			Field:   "version",
			Message: "must contain 1 to 64 letters, digits, dots, underscores, plus signs, or hyphens",
		})
	}
	if count := len([]rune(r.Name)); count < 1 || count > 64 {
		errs = append(errs, ValidationError{Field: "name", Message: "must contain 1 to 64 characters"})
	}
	if count := len([]rune(r.Description)); count > 280 {
		errs = append(errs, ValidationError{Field: "description", Message: "must contain at most 280 characters"})
	}
	if len(r.Tags) > 10 {
		errs = append(errs, ValidationError{Field: "tags", Message: "must contain at most 10 tags"})
	}
	seenTags := make(map[string]struct{}, len(r.Tags))
	for index, tag := range r.Tags {
		field := fmt.Sprintf("tags[%d]", index)
		if !releaseTagPattern.MatchString(tag) {
			errs = append(errs, ValidationError{Field: field, Message: "invalid tag"})
			continue
		}
		if _, exists := seenTags[tag]; exists {
			errs = append(errs, ValidationError{Field: field, Message: "duplicate tag"})
		}
		seenTags[tag] = struct{}{}
	}
	if r.Homepage != "" {
		errs = append(errs, validateReleaseURL("homepage", r.Homepage, false)...)
	}
	if r.Icon != "" {
		errs = append(errs, validateReleaseURL("icon", r.Icon, true)...)
	}
	errs = append(errs, validateReleaseHealth(r.Health, "health")...)
	if r.Homepage == "" && r.Ingress == nil {
		errs = append(errs, ValidationError{Field: "homepage", Message: "is required when ingress is not configured"})
	}

	if source {
		if r.Build == nil || r.Build.Command == "" {
			errs = append(errs, ValidationError{Field: "build.command", Message: "is required"})
		}
		if r.Build != nil && (r.Build.TimeoutSeconds < 0 || r.Build.TimeoutSeconds > 3600) {
			errs = append(errs, ValidationError{
				Field:   "build.timeoutSeconds",
				Message: "must be between 1 and 3600 when set",
			})
		}
		if r.Build != nil {
			if problem := relativePathProblem(r.Build.WorkingDirectory, true); problem != "" {
				errs = append(errs, ValidationError{Field: "build.workingDirectory", Message: problem})
			}
		}
	} else if r.Build != nil {
		errs = append(errs, ValidationError{Field: "build", Message: "must not be present in an uploaded package"})
	}

	if len(r.Package.Include) == 0 {
		errs = append(errs, ValidationError{Field: "package.include", Message: "must contain at least one pattern"})
	} else if len(r.Package.Include) > 32 {
		errs = append(errs, ValidationError{Field: "package.include", Message: "must contain at most 32 patterns"})
	}
	seenPatterns := make(map[string]struct{}, len(r.Package.Include))
	for index, pattern := range r.Package.Include {
		field := fmt.Sprintf("package.include[%d]", index)
		if problem := globProblem(pattern); problem != "" {
			errs = append(errs, ValidationError{Field: field, Message: problem})
			continue
		}
		if _, exists := seenPatterns[pattern]; exists {
			errs = append(errs, ValidationError{Field: field, Message: "duplicate pattern"})
		}
		seenPatterns[pattern] = struct{}{}
	}

	errs = append(errs, r.validateServiceTargets()...)
	if problem := relativePathProblem(r.Service.Entrypoint, false); problem != "" {
		errs = append(errs, ValidationError{Field: "service.entrypoint", Message: problem})
	}
	if problem := relativePathProblem(r.Service.WorkingDirectory, true); problem != "" {
		errs = append(errs, ValidationError{Field: "service.workingDirectory", Message: problem})
	}
	if r.Service.StartTimeoutSeconds < 0 || r.Service.StartTimeoutSeconds > 600 {
		errs = append(errs, ValidationError{
			Field:   "service.startTimeoutSeconds",
			Message: "must be between 1 and 600 when set",
		})
	}
	for index, argument := range r.Service.Arguments {
		field := fmt.Sprintf("service.arguments[%d]", index)
		if len(argument) > 2048 {
			errs = append(errs, ValidationError{Field: field, Message: "must contain at most 2048 characters"})
		}
		if strings.ContainsAny(argument, "\x00\r\n") {
			errs = append(errs, ValidationError{Field: field, Message: "must not contain control characters"})
		}
		if isAbsoluteOrTraversalArgument(argument) {
			errs = append(errs, ValidationError{Field: field, Message: "must not reference an absolute path or traverse outside the package"})
		}
	}
	if len(r.Service.Environment) > maxServiceEnvironment {
		errs = append(errs, ValidationError{
			Field:   "service.environment",
			Message: fmt.Sprintf("must contain at most %d variables", maxServiceEnvironment),
		})
	}
	for name, value := range r.Service.Environment {
		field := fmt.Sprintf("service.environment[%q]", name)
		if strings.EqualFold(name, reservedLogEnvironment) {
			errs = append(errs, ValidationError{
				Field:   field,
				Message: reservedLogEnvironment + " is reserved for SuperWisdom",
			})
			continue
		}
		if !environmentNamePattern.MatchString(name) {
			errs = append(errs, ValidationError{
				Field:   field,
				Message: "name must match ^[A-Za-z_][A-Za-z0-9_]{0,127}$",
			})
			continue
		}
		if len([]rune(value)) > maxEnvironmentValue {
			errs = append(errs, ValidationError{
				Field:   field,
				Message: fmt.Sprintf("value must contain at most %d characters", maxEnvironmentValue),
			})
		}
		if containsUnsafeEnvironmentValue(value) {
			errs = append(errs, ValidationError{
				Field:   field,
				Message: "value must not contain NUL, line breaks, or other control characters",
			})
		}
	}

	if len(r.Data.Directories) > maxDataDirectories {
		errs = append(errs, ValidationError{
			Field:   "data.directories",
			Message: fmt.Sprintf("must contain at most %d directories", maxDataDirectories),
		})
	}
	seenDirectories := make(map[string]struct{}, len(r.Data.Directories))
	for index, directory := range r.Data.Directories {
		field := fmt.Sprintf("data.directories[%d]", index)
		if problem := relativePathProblem(directory, false); problem != "" {
			errs = append(errs, ValidationError{Field: field, Message: problem})
			continue
		}
		if reservedDataDirectory(directory) {
			errs = append(errs, ValidationError{Field: field, Message: "must not overlap SuperWisdom installation directories"})
		}
		key := strings.ToLower(directory)
		if _, exists := seenDirectories[key]; exists {
			errs = append(errs, ValidationError{Field: field, Message: "duplicate directory"})
		}
		seenDirectories[key] = struct{}{}
	}

	switch r.Backup.Mode {
	case "none":
		if r.Backup.Keep != 0 {
			errs = append(errs, ValidationError{Field: "backup.keep", Message: "must be empty when backup.mode is none"})
		}
	case "copy":
		if r.Backup.Keep < 0 || r.Backup.Keep > 10 {
			errs = append(errs, ValidationError{Field: "backup.keep", Message: "must be between 1 and 10 when set"})
		}
	default:
		errs = append(errs, ValidationError{Field: "backup.mode", Message: "must be none or copy"})
	}

	if r.Ingress != nil {
		if !ingressHostPattern.MatchString(r.Ingress.Host) {
			errs = append(errs, ValidationError{
				Field:   "ingress.host",
				Message: "must be a DNS hostname with at least two labels",
			})
		}
		host, port, err := net.SplitHostPort(r.Ingress.Upstream)
		if err != nil || host != "127.0.0.1" {
			errs = append(errs, ValidationError{
				Field:   "ingress.upstream",
				Message: "must use 127.0.0.1:<port>",
			})
		} else if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			errs = append(errs, ValidationError{Field: "ingress.upstream", Message: "port must be between 1 and 65535"})
		}
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

// validateServiceTargets enforces the per-version service declaration rules.
func (r *Release) validateServiceTargets() ValidationErrors {
	var errs ValidationErrors
	switch r.Contract {
	case ReleaseContractV1:
		if r.Service.Windows != nil {
			errs = append(errs, ValidationError{
				Field:   "service.windows",
				Message: "is not allowed in " + ReleaseContractV1 + "; use service.name",
			})
		}
		if r.Service.Linux != nil {
			errs = append(errs, ValidationError{
				Field:   "service.linux",
				Message: "is not allowed in " + ReleaseContractV1,
			})
		}
		if !releaseServicePattern.MatchString(r.Service.Name) {
			errs = append(errs, ValidationError{
				Field:   "service.name",
				Message: "must be a SuperWisdom.* Windows service name",
			})
		}
	case ReleaseContractV2:
		if r.Service.Name != "" {
			errs = append(errs, ValidationError{
				Field:   "service.name",
				Message: "must not be set in " + ReleaseContractV2 + "; use service.windows.name",
			})
		}
		if r.Service.Windows == nil && r.Service.Linux == nil {
			errs = append(errs, ValidationError{
				Field:   "service",
				Message: "must declare service.windows, service.linux, or both in " + ReleaseContractV2,
			})
		}
		if r.Service.Windows != nil && !releaseServicePattern.MatchString(r.Service.Windows.Name) {
			errs = append(errs, ValidationError{
				Field:   "service.windows.name",
				Message: "must be a SuperWisdom.* Windows service name",
			})
		}
		if r.Service.Linux != nil && !releaseUnitPattern.MatchString(r.Service.Linux.Unit) {
			errs = append(errs, ValidationError{
				Field:   "service.linux.unit",
				Message: "must be a superwisdom-*.service systemd unit",
			})
		}
	}
	return errs
}

// Resolve fills ServiceName and ServiceAvailable for goos. A release without a
// declaration for the running platform stays available=false; callers must
// return a clear error instead of using an empty service name.
func (r *Release) Resolve(goos string) {
	r.ServiceName = ""
	r.ServiceAvailable = false
	r.ServiceResolved = true
	switch goos {
	case "windows":
		if name := r.WindowsServiceName(); name != "" {
			r.ServiceName = name
			r.ServiceAvailable = true
		}
	case "linux":
		if unit := r.LinuxUnitName(); unit != "" {
			r.ServiceName = unit
			r.ServiceAvailable = true
		}
	}
}

// ServiceTarget returns the resolved service target. It falls back to the
// declared name for releases built in memory without Resolve (tests and
// package inspection on the development machine).
func (r Release) ServiceTarget() (string, bool) {
	if r.ServiceResolved {
		return r.ServiceName, r.ServiceAvailable
	}
	if name := r.WindowsServiceName(); name != "" {
		return name, true
	}
	return "", false
}

// WindowsServiceName returns the Windows service declared by a v1 or v2
// release, or an empty string when the release does not declare one.
func (r Release) WindowsServiceName() string {
	if r.Contract == ReleaseContractV2 {
		if r.Service.Windows != nil {
			return r.Service.Windows.Name
		}
		return ""
	}
	return r.Service.Name
}

// LinuxUnitName returns the systemd unit declared by a v2 release.
func (r Release) LinuxUnitName() string {
	if r.Service.Linux != nil {
		return r.Service.Linux.Unit
	}
	return ""
}

func (r Release) Sanitized() Release {
	result := r
	result.Build = nil
	result.Tags = append([]string(nil), r.Tags...)
	result.Package.Include = append([]string(nil), r.Package.Include...)
	result.Service.Arguments = append([]string(nil), r.Service.Arguments...)
	if r.Service.Environment != nil {
		result.Service.Environment = make(map[string]string, len(r.Service.Environment))
		for name, value := range r.Service.Environment {
			result.Service.Environment[name] = value
		}
	}
	result.Data.Directories = append([]string(nil), r.Data.Directories...)
	if r.Ingress != nil {
		ingress := *r.Ingress
		result.Ingress = &ingress
	}
	return result
}

func MarshalRelease(item Release) ([]byte, error) {
	data, err := json.MarshalIndent(item.Sanitized(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func ValidID(value string) bool {
	return releaseIDPattern.MatchString(value)
}

func ValidServiceName(value string) bool {
	return releaseServicePattern.MatchString(value)
}

func BuildTimeout(item Release) int {
	if item.Build != nil && item.Build.TimeoutSeconds > 0 {
		return item.Build.TimeoutSeconds
	}
	return defaultBuildTimeout
}

func StartTimeoutSeconds(item Release) int {
	if item.Service.StartTimeoutSeconds > 0 {
		return item.Service.StartTimeoutSeconds
	}
	return defaultServiceTimeout
}

func BackupKeep(item Release) int {
	if item.Backup.Mode != "copy" {
		return 0
	}
	if item.Backup.Keep > 0 {
		return item.Backup.Keep
	}
	return 2
}

func normalizeRelative(raw string, allowDot bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if allowDot {
			return "."
		}
		return ""
	}
	raw = strings.ReplaceAll(raw, `\`, "/")
	clean := path.Clean(raw)
	if clean == "." && !allowDot {
		return ""
	}
	return clean
}

func normalizeGlob(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.ReplaceAll(raw, `\`, "/")
	if raw == "" {
		return ""
	}
	for strings.Contains(raw, "//") {
		raw = strings.ReplaceAll(raw, "//", "/")
	}
	raw = strings.TrimPrefix(raw, "./")
	if strings.Count(raw, "/") == 0 {
		return raw
	}
	parts := strings.Split(raw, "/")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(cleaned) == 0 {
				return "../" + strings.Join(parts, "/")
			}
			cleaned = cleaned[:len(cleaned)-1]
		default:
			cleaned = append(cleaned, part)
		}
	}
	return strings.Join(cleaned, "/")
}

func relativePathProblem(raw string, allowDot bool) string {
	if raw == "" {
		if allowDot {
			return ""
		}
		return "is required"
	}
	if strings.Contains(raw, "\x00") {
		return "must not contain NUL"
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "must be relative, not absolute"
	}
	if len(raw) >= 2 && raw[1] == ':' {
		return "must be relative, not an absolute drive path"
	}
	if raw == "." && !allowDot {
		return "must name a file"
	}
	clean := normalizeGlob(raw)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "must not traverse outside the package"
	}
	if strings.ContainsAny(raw, "\r\n") {
		return "must not contain line breaks"
	}
	return ""
}

func globProblem(raw string) string {
	if raw == "" {
		return "must not be empty"
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "must be relative"
	}
	if len(raw) >= 2 && raw[1] == ':' {
		return "must not be an absolute drive path"
	}
	clean := path.Clean(raw)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "must not traverse outside the project"
	}
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "must not contain control characters"
	}
	if raw == "." {
		return "must select files, not the project root"
	}
	return ""
}

func reservedDataDirectory(raw string) bool {
	first := strings.ToLower(strings.SplitN(path.Clean(raw), "/", 2)[0])
	switch first {
	case "app", "releases", "service", "config", "logs", "backups":
		return true
	default:
		return false
	}
}

func validateReleaseURL(field, raw string, image bool) ValidationErrors {
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" {
		return ValidationErrors{{Field: field, Message: "must be a valid URL"}}
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return ValidationErrors{{Field: field, Message: "must use http or https"}}
	}
	if target.User != nil {
		return ValidationErrors{{Field: field, Message: "must not contain credentials"}}
	}
	if image && target.Scheme != "https" && !isLoopbackHost(target.Hostname()) {
		return ValidationErrors{{Field: field, Message: "must use https outside loopback"}}
	}
	return nil
}

func validateReleaseHealth(raw, field string) ValidationErrors {
	if raw == "" {
		return ValidationErrors{{Field: field, Message: "is required"}}
	}
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" {
		return ValidationErrors{{Field: field, Message: "must be a valid URL"}}
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return ValidationErrors{{Field: field, Message: "must use http or https"}}
	}
	if target.User != nil {
		return ValidationErrors{{Field: field, Message: "must not contain credentials"}}
	}
	if !isLoopbackHost(target.Hostname()) {
		return ValidationErrors{{Field: field, Message: "must target this host over loopback"}}
	}
	if target.Fragment != "" {
		return ValidationErrors{{Field: field, Message: "must not contain a fragment"}}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isAbsoluteOrTraversalArgument(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return true
	}
	if len(trimmed) >= 2 && trimmed[1] == ':' {
		return true
	}
	if strings.HasPrefix(trimmed, `\`) || strings.HasPrefix(trimmed, "/") {
		return true
	}
	cleaned := path.Clean(strings.ReplaceAll(trimmed, `\`, "/"))
	return cleaned == ".." || strings.HasPrefix(cleaned, "../")
}

func containsUnsafeEnvironmentValue(value string) bool {
	for _, character := range value {
		if character == '\t' {
			continue
		}
		if character < 0x20 || character == 0x7f {
			return true
		}
	}
	return false
}
