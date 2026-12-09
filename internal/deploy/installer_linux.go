//go:build linux

package deploy

func newServiceInstaller(manager *Manager) serviceInstaller {
	return &systemdInstaller{manager: manager}
}

// requiresWinSW reports whether the platform service installer needs a fixed
// WinSW executable.
func requiresWinSW() bool {
	return false
}
