package deploy

import (
	"context"
	"sync"

	"github.com/wisdomLei/superwisdom-panel/internal/ingress"
)

type fakeIngress struct {
	mu          sync.Mutex
	applied     []ingress.Site
	removed     []string
	restored    []ingress.Change
	failApply   error
	failRemove  error
	failRestore error
}

func (f *fakeIngress) Validate(context.Context, ingress.Site) error {
	return nil
}

func (f *fakeIngress) Apply(_ context.Context, site ingress.Site) (ingress.Change, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failApply != nil {
		return ingress.Change{}, f.failApply
	}
	f.applied = append(f.applied, site)
	return ingress.Change{
		ServiceID: site.ServiceID,
		Path:      `C:\fake\` + site.ServiceID + ".conf",
		Host:      site.Host,
		Upstream:  site.Upstream,
		Changed:   true,
	}, nil
}

func (f *fakeIngress) Remove(_ context.Context, serviceID string) (ingress.Change, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRemove != nil {
		return ingress.Change{}, f.failRemove
	}
	f.removed = append(f.removed, serviceID)
	return ingress.Change{
		ServiceID: serviceID,
		Path:      `C:\fake\` + serviceID + ".conf",
		Changed:   true,
	}, nil
}

func (f *fakeIngress) Restore(_ context.Context, change ingress.Change) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRestore != nil {
		return f.failRestore
	}
	f.restored = append(f.restored, change)
	return nil
}

func (f *fakeIngress) Example(site ingress.Site) string {
	return "# Managed by SuperWisdom panel; service id: " + site.ServiceID + ".\nserver_name " + site.Host + ";\n"
}

func (f *fakeIngress) appliedSites() []ingress.Site {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ingress.Site(nil), f.applied...)
}

func (f *fakeIngress) removedServices() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}

func (f *fakeIngress) restoredChanges() []ingress.Change {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ingress.Change(nil), f.restored...)
}
