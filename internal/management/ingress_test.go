package management

import (
	"context"
	"sync"

	"github.com/wisdomLei/superwisdom-panel/internal/ingress"
)

type fakeIngress struct {
	mu      sync.Mutex
	removed []string
	fail    error
}

func (f *fakeIngress) Validate(context.Context, ingress.Site) error {
	return nil
}

func (f *fakeIngress) Apply(_ context.Context, site ingress.Site) (ingress.Change, error) {
	return ingress.Change{ServiceID: site.ServiceID, Host: site.Host, Changed: true}, nil
}

func (f *fakeIngress) Remove(_ context.Context, serviceID string) (ingress.Change, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return ingress.Change{}, f.fail
	}
	f.removed = append(f.removed, serviceID)
	return ingress.Change{ServiceID: serviceID, Changed: true}, nil
}

func (f *fakeIngress) Restore(context.Context, ingress.Change) error {
	return nil
}

func (f *fakeIngress) Example(site ingress.Site) string {
	return "server_name " + site.Host + ";\n"
}

func (f *fakeIngress) removedServices() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}

func (f *fakeIngress) setFailure(err error) {
	f.mu.Lock()
	f.fail = err
	f.mu.Unlock()
}
