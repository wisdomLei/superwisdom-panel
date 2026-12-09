//go:build windows

package deploy

func newServiceInstaller(manager *Manager) serviceInstaller {
	return &winswInstaller{manager: manager}
}

// requiresWinSW reports whether the platform service installer needs a fixed
// WinSW executable.
func requiresWinSW() bool {
	return true
}
