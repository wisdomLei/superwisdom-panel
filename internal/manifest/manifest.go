package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

const SchemaVersion = 1

var (
	idPattern      = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`)
	servicePattern = regexp.MustCompile(`^SuperWisdom\.[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	tagPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	actionSet      = map[string]struct{}{
		"start":   {},
		"stop":    {},
		"restart": {},
	}
)

// Manifest is the versioned contract between a project and SuperWisdom panel.
type Manifest struct {
	Schema        string      `json:"$schema,omitempty"`
	SchemaVersion int         `json:"schemaVersion"`
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Description   string      `json:"description,omitempty"`
	Homepage      string      `json:"homepage"`
	Icon          string      `json:"icon,omitempty"`
	Tags          []string    `json:"tags,omitempty"`
	Version       string      `json:"version,omitempty"`
	Health        string      `json:"health,omitempty"`
	Control       Control     `json:"control,omitempty"`
	Runtime       Runtime     `json:"runtime,omitempty"`
	Management    *Management `json:"management,omitempty"`
}

type Control struct {
	Type    string   `json:"type,omitempty"`
	Target  string   `json:"target,omitempty"`
	Actions []string `json:"actions,omitempty"`
}

type Runtime struct {
	Port                int `json:"port,omitempty"`
	StartTimeoutSeconds int `json:"startTimeoutSeconds,omitempty"`
}

type Management struct {
	Directory string           `json:"directory"`
	Logs      *LogsPolicy      `json:"logs,omitempty"`
	Uninstall *UninstallPolicy `json:"uninstall,omitempty"`
}

type LogsPolicy struct {
	Directory string `json:"directory"`
}

type UninstallPolicy struct {
	Mode string `json:"mode"`
}

type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return e.Field + ": " + e.Message
}

type ValidationErrors []ValidationError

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

// Parse decodes one strict JSON manifest and validates it.
func Parse(data []byte) (Manifest, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var item Manifest
	if err := dec.Decode(&item); err != nil {
		return Manifest{}, fmt.Errorf("decode manifest: %w", err)
	}
	if err := ensureEOF(dec); err != nil {
		return Manifest{}, err
	}
	item.Normalize()
	if err := item.Validate(); err != nil {
		return Manifest{}, err
	}
	return item, nil
}

func Decode(r io.Reader) (Manifest, error) {
	data, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return Manifest{}, fmt.Errorf("read manifest: %w", err)
	}
	return Parse(data)
}

func ensureEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err == io.EOF {
		return nil
	} else if err != nil {
		return fmt.Errorf("decode manifest: %w", err)
	}
	return fmt.Errorf("decode manifest: trailing JSON value")
}

func (m *Manifest) Normalize() {
	m.Schema = strings.TrimSpace(m.Schema)
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	m.Description = strings.TrimSpace(m.Description)
	m.Homepage = strings.TrimSpace(m.Homepage)
	m.Icon = strings.TrimSpace(m.Icon)
	m.Version = strings.TrimSpace(m.Version)
	m.Health = strings.TrimSpace(m.Health)
	m.Control.Type = strings.ToLower(strings.TrimSpace(m.Control.Type))
	m.Control.Target = strings.TrimSpace(m.Control.Target)
	if m.Control.Type == "" {
		m.Control.Type = "none"
	}
	for i := range m.Control.Actions {
		m.Control.Actions[i] = strings.ToLower(strings.TrimSpace(m.Control.Actions[i]))
	}
	for i := range m.Tags {
		m.Tags[i] = strings.ToLower(strings.TrimSpace(m.Tags[i]))
	}
	if m.Management != nil {
		m.Management.Directory = strings.TrimSpace(m.Management.Directory)
		if m.Management.Logs != nil {
			m.Management.Logs.Directory = strings.TrimSpace(m.Management.Logs.Directory)
		}
		if m.Management.Uninstall != nil {
			m.Management.Uninstall.Mode = strings.ToLower(strings.TrimSpace(m.Management.Uninstall.Mode))
		}
	}
}

func (m Manifest) Validate() error {
	var errs ValidationErrors

	if m.SchemaVersion != SchemaVersion {
		errs = append(errs, ValidationError{
			Field:   "schemaVersion",
			Message: fmt.Sprintf("must be %d", SchemaVersion),
		})
	}
	if !idPattern.MatchString(m.ID) {
		errs = append(errs, ValidationError{
			Field:   "id",
			Message: "must match ^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$",
		})
	}
	if n := len([]rune(m.Name)); n < 1 || n > 64 {
		errs = append(errs, ValidationError{
			Field:   "name",
			Message: "must contain 1 to 64 characters",
		})
	}
	if n := len([]rune(m.Description)); n > 280 {
		errs = append(errs, ValidationError{
			Field:   "description",
			Message: "must contain at most 280 characters",
		})
	}
	if n := len([]rune(m.Version)); n > 64 {
		errs = append(errs, ValidationError{
			Field:   "version",
			Message: "must contain at most 64 characters",
		})
	}
	errs = append(errs, validateHTTPURL("homepage", m.Homepage, true, false)...)
	errs = append(errs, validateHTTPURL("icon", m.Icon, false, true)...)
	errs = append(errs, validateHTTPURL("health", m.Health, false, false)...)

	if len(m.Tags) > 10 {
		errs = append(errs, ValidationError{
			Field:   "tags",
			Message: "must contain at most 10 tags",
		})
	}
	seenTags := make(map[string]struct{}, len(m.Tags))
	for i, tag := range m.Tags {
		field := fmt.Sprintf("tags[%d]", i)
		if !tagPattern.MatchString(tag) {
			errs = append(errs, ValidationError{Field: field, Message: "invalid tag"})
			continue
		}
		if _, ok := seenTags[tag]; ok {
			errs = append(errs, ValidationError{Field: field, Message: "duplicate tag"})
		}
		seenTags[tag] = struct{}{}
	}

	switch m.Control.Type {
	case "none":
		if m.Control.Target != "" {
			errs = append(errs, ValidationError{Field: "control.target", Message: "must be empty when control.type is none"})
		}
		if len(m.Control.Actions) != 0 {
			errs = append(errs, ValidationError{Field: "control.actions", Message: "must be empty when control.type is none"})
		}
	case "windows-service":
		if !servicePattern.MatchString(m.Control.Target) {
			errs = append(errs, ValidationError{
				Field:   "control.target",
				Message: "must be a SuperWisdom.* Windows service name",
			})
		}
		if len(m.Control.Actions) == 0 {
			errs = append(errs, ValidationError{
				Field:   "control.actions",
				Message: "must contain at least one action",
			})
		}
		seen := make(map[string]struct{}, len(m.Control.Actions))
		for i, action := range m.Control.Actions {
			field := fmt.Sprintf("control.actions[%d]", i)
			if _, ok := actionSet[action]; !ok {
				errs = append(errs, ValidationError{Field: field, Message: "must be start, stop, or restart"})
				continue
			}
			if _, ok := seen[action]; ok {
				errs = append(errs, ValidationError{Field: field, Message: "duplicate action"})
			}
			seen[action] = struct{}{}
		}
	default:
		errs = append(errs, ValidationError{
			Field:   "control.type",
			Message: "must be none or windows-service",
		})
	}

	if m.Management != nil {
		if m.Control.Type != "windows-service" {
			errs = append(errs, ValidationError{
				Field:   "management",
				Message: "may only be used with control.type windows-service",
			})
		}
		if err := validateManagementDirectory(m.Management.Directory); err != "" {
			errs = append(errs, ValidationError{Field: "management.directory", Message: err})
		}
		if m.Management.Logs != nil {
			if err := validateLogsDirectory(m.Management.Logs.Directory); err != "" {
				errs = append(errs, ValidationError{Field: "management.logs.directory", Message: err})
			}
		}
		if m.Management.Uninstall != nil && m.Management.Uninstall.Mode != "quarantine" {
			errs = append(errs, ValidationError{
				Field:   "management.uninstall.mode",
				Message: "must be quarantine",
			})
		}
	}

	if m.Runtime.Port < 0 || m.Runtime.Port > 65535 {
		errs = append(errs, ValidationError{Field: "runtime.port", Message: "must be between 1 and 65535 when set"})
	}
	if m.Runtime.StartTimeoutSeconds < 0 || m.Runtime.StartTimeoutSeconds > 600 {
		errs = append(errs, ValidationError{
			Field:   "runtime.startTimeoutSeconds",
			Message: "must be between 1 and 600 when set",
		})
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

func validateManagementDirectory(raw string) string {
	if raw == "" {
		return "is required"
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`) {
		return "must be an absolute local path, not a UNC or device path"
	}
	if !filepath.IsAbs(raw) {
		return "must be an absolute local path"
	}
	volume := filepath.VolumeName(raw)
	if volume == "" {
		return "must include a local volume"
	}
	clean := filepath.Clean(raw)
	if clean == volume || clean == volume+string(filepath.Separator) {
		return "must not be a volume root"
	}
	return ""
}

func validateLogsDirectory(raw string) string {
	if raw == "" {
		return "is required"
	}
	if strings.Contains(raw, ":") {
		return "must be a relative path without a drive or alternate data stream"
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`) {
		return "must be a relative path, not a UNC or device path"
	}
	if strings.HasPrefix(raw, `\`) || strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return "must be a relative project path"
	}
	for _, char := range raw {
		if char < 0x20 || char == 0x7f {
			return "must not contain control characters"
		}
	}
	for _, part := range strings.FieldsFunc(strings.ReplaceAll(raw, `\`, "/"), func(char rune) bool {
		return char == '/'
	}) {
		if part == "." || part == ".." {
			return "must not contain . or .. path segments"
		}
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	if normalized != strings.Trim(normalized, "/") || strings.Contains(normalized, "//") {
		return "must not contain empty path segments"
	}
	return ""
}

func validateHTTPURL(field, raw string, required, allowImageOnly bool) ValidationErrors {
	if raw == "" {
		if required {
			return ValidationErrors{{Field: field, Message: "is required"}}
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ValidationErrors{{Field: field, Message: "must be a valid URL"}}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ValidationErrors{{Field: field, Message: "must use http or https"}}
	}
	if u.Host == "" || u.Hostname() == "" {
		return ValidationErrors{{Field: field, Message: "must contain a host"}}
	}
	if u.User != nil {
		return ValidationErrors{{Field: field, Message: "must not contain credentials"}}
	}
	if allowImageOnly && u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
		return ValidationErrors{{Field: field, Message: "must use https outside loopback"}}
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

// ValidateHealthTarget enforces the local-only health-check policy by default.
func (m Manifest) ValidateHealthTarget(allowRemote bool) error {
	if m.Health == "" {
		return nil
	}
	u, err := url.Parse(m.Health)
	if err != nil {
		return fmt.Errorf("parse health URL: %w", err)
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			return nil
		}
		if allowRemote && ip.IsPrivate() {
			return nil
		}
		return fmt.Errorf("health URL must target loopback unless remote health checks are enabled")
	}
	if !allowRemote {
		return fmt.Errorf("health URL host %q is not loopback", host)
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("resolve health host %q: %w", host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("health host %q has no addresses", host)
	}
	for _, ip := range ips {
		if !ip.IsLoopback() && !ip.IsPrivate() {
			return fmt.Errorf("health host %q resolves to a public address", host)
		}
	}
	return nil
}

func (m Manifest) HasAction(action string) bool {
	for _, candidate := range m.Control.Actions {
		if candidate == action {
			return true
		}
	}
	return false
}
