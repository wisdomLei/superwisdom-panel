package server

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/control"
	"github.com/wisdomLei/superwisdom-panel/internal/health"
	"github.com/wisdomLei/superwisdom-panel/internal/manifest"
	"github.com/wisdomLei/superwisdom-panel/internal/registry"
)

type CatalogOptions struct {
	ServicesDir    string
	ControlEnabled bool
	ActionTimeout  time.Duration
	Checker        *health.Checker
	Manager        control.Manager
	CacheTTL       time.Duration
}

type Catalog struct {
	servicesDir    string
	controlEnabled bool
	actionTimeout  time.Duration
	checker        *health.Checker
	manager        control.Manager
	cacheTTL       time.Duration

	mu       sync.Mutex
	cached   Snapshot
	cachedAt time.Time
}

type Snapshot struct {
	GeneratedAt time.Time            `json:"generatedAt"`
	Summary     Summary              `json:"summary"`
	Services    []ServiceView        `json:"services"`
	Errors      []registry.LoadError `json:"errors,omitempty"`
}

type Summary struct {
	Total     int `json:"total"`
	Healthy   int `json:"healthy"`
	Unhealthy int `json:"unhealthy"`
	Unknown   int `json:"unknown"`
	Managed   int `json:"managed"`
	Running   int `json:"running"`
}

type ServiceView struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Homepage    string        `json:"homepage"`
	Host        string        `json:"host"`
	Icon        string        `json:"icon,omitempty"`
	Tags        []string      `json:"tags,omitempty"`
	Version     string        `json:"version,omitempty"`
	Runtime     RuntimeView   `json:"runtime,omitempty"`
	Control     ControlView   `json:"control"`
	Health      health.Result `json:"health"`
	File        string        `json:"file"`
}

type RuntimeView struct {
	Port                int `json:"port,omitempty"`
	StartTimeoutSeconds int `json:"startTimeoutSeconds,omitempty"`
}

type ControlView struct {
	Type    string   `json:"type"`
	Target  string   `json:"target,omitempty"`
	Managed bool     `json:"managed"`
	Enabled bool     `json:"enabled"`
	Actions []string `json:"actions,omitempty"`
	State   string   `json:"state,omitempty"`
	PID     uint32   `json:"pid,omitempty"`
	Error   string   `json:"error,omitempty"`
}

func NewCatalog(options CatalogOptions) *Catalog {
	if options.ActionTimeout <= 0 {
		options.ActionTimeout = 45 * time.Second
	}
	if options.CacheTTL <= 0 {
		options.CacheTTL = 5 * time.Second
	}
	if options.Checker == nil {
		options.Checker = health.New(3*time.Second, false)
	}
	if options.Manager == nil {
		options.Manager = control.NewManager(control.Options{})
	}
	return &Catalog{
		servicesDir:    options.ServicesDir,
		controlEnabled: options.ControlEnabled,
		actionTimeout:  options.ActionTimeout,
		checker:        options.Checker,
		manager:        options.Manager,
		cacheTTL:       options.CacheTTL,
	}
}

func (c *Catalog) Get(ctx context.Context, force bool) Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	if !force && !c.cachedAt.IsZero() && now.Sub(c.cachedAt) < c.cacheTTL {
		return c.cached
	}

	loaded := registry.LoadDir(c.servicesDir)
	targets := make([]health.Target, 0, len(loaded.Services))
	for _, service := range loaded.Services {
		if service.Manifest.Health != "" {
			targets = append(targets, health.Target{ID: service.Manifest.ID, URL: service.Manifest.Health})
		}
	}
	healthResults := c.checker.CheckAll(ctx, targets)

	snapshot := Snapshot{
		GeneratedAt: time.Now().UTC(),
		Services:    make([]ServiceView, 0, len(loaded.Services)),
		Errors:      loaded.Errors,
	}
	for _, service := range loaded.Services {
		item := service.Manifest
		result, ok := healthResults[item.ID]
		if !ok {
			result = health.Result{Status: health.StatusUnknown, CheckedAt: snapshot.GeneratedAt}
		}
		view := buildServiceView(item, service.File, result, c.controlEnabled, c.manager, ctx)
		snapshot.Services = append(snapshot.Services, view)

		snapshot.Summary.Total++
		switch view.Health.Status {
		case health.StatusHealthy:
			snapshot.Summary.Healthy++
		case health.StatusUnhealthy:
			snapshot.Summary.Unhealthy++
		default:
			snapshot.Summary.Unknown++
		}
		if view.Control.Managed {
			snapshot.Summary.Managed++
		}
		if view.Control.State == "running" {
			snapshot.Summary.Running++
		}
	}

	c.cached = snapshot
	c.cachedAt = now
	return snapshot
}

func (c *Catalog) Invalidate() {
	c.mu.Lock()
	c.cachedAt = time.Time{}
	c.mu.Unlock()
}

func (c *Catalog) ActionTimeout(item manifest.Manifest) time.Duration {
	timeout := c.actionTimeout
	if item.Runtime.StartTimeoutSeconds > 0 {
		requested := time.Duration(item.Runtime.StartTimeoutSeconds) * time.Second
		if requested < timeout {
			timeout = requested
		}
	}
	return timeout
}

func (c *Catalog) FindManifest(id string) (manifest.Manifest, string, bool) {
	loaded := registry.LoadDir(c.servicesDir)
	for _, service := range loaded.Services {
		if strings.EqualFold(service.Manifest.ID, id) {
			return service.Manifest, service.File, true
		}
	}
	return manifest.Manifest{}, "", false
}

func (c *Catalog) Manager() control.Manager {
	return c.manager
}

func (c *Catalog) ControlEnabled() bool {
	return c.controlEnabled
}

func buildServiceView(item manifest.Manifest, file string, result health.Result, controlEnabled bool, manager control.Manager, ctx context.Context) ServiceView {
	host := ""
	if parsed, err := url.Parse(item.Homepage); err == nil {
		host = parsed.Host
	}
	view := ServiceView{
		ID:          item.ID,
		Name:        item.Name,
		Description: item.Description,
		Homepage:    item.Homepage,
		Host:        host,
		Icon:        item.Icon,
		Tags:        append([]string(nil), item.Tags...),
		Version:     item.Version,
		Runtime: RuntimeView{
			Port:                item.Runtime.Port,
			StartTimeoutSeconds: item.Runtime.StartTimeoutSeconds,
		},
		Control: ControlView{
			Type:    item.Control.Type,
			Managed: item.Control.ServiceAvailable,
			Actions: append([]string(nil), item.Control.Actions...),
			Enabled: controlEnabled && item.Control.ServiceAvailable,
		},
		Health: result,
		File:   file,
	}
	if view.Control.Managed {
		view.Control.Target = item.Control.Service
		status := manager.Status(ctx, item.Control.Service)
		view.Control.State = status.State
		view.Control.PID = status.PID
		view.Control.Error = status.Error
	}
	return view
}

func (s Snapshot) Find(id string) (ServiceView, bool) {
	for _, service := range s.Services {
		if strings.EqualFold(service.ID, id) {
			return service, true
		}
	}
	return ServiceView{}, false
}
