package deploy

import "context"

// installSpec carries the resolved values one installer needs. ServiceName is
// the target for the running platform (Windows service name or systemd unit).
type installSpec struct {
	InstallRoot  string
	Release      Release
	ServiceName  string
	FirstInstall bool
}

// serviceInstaller owns the platform-specific service configuration: the WinSW
// XML on Windows and the systemd unit on Linux. The deployment flow still
// starts and stops the service through control.Manager (StepStart and the
// rollback path); installers only write configuration and register the unit.
type serviceInstaller interface {
	// Backup saves the current service configuration before a switch. It
	// returns an opaque identifier that Restore understands, or an empty string
	// when there is nothing to restore.
	Backup(record jobRecord, spec installSpec) (string, error)
	// Configure writes the service configuration and registers the service.
	Configure(ctx context.Context, spec installSpec) error
	// Restore restores a backup produced by Backup.
	Restore(ctx context.Context, spec installSpec, backup string) error
	// Uninstall removes the service definition.
	Uninstall(ctx context.Context, spec installSpec) error
}

// installationSpec builds the installer input from a job record and release.
func (m *Manager) installationSpec(record jobRecord, release Release) installSpec {
	name, _ := release.ServiceTarget()
	if name == "" {
		name = record.TargetService
	}
	return installSpec{
		InstallRoot:  record.InstallRoot,
		Release:      release,
		ServiceName:  name,
		FirstInstall: record.FirstInstall,
	}
}
