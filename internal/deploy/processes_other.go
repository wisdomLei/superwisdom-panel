//go:build !windows && !linux

package deploy

import "time"

// stopProcessesUnderApp is a no-op outside Windows: the deployment manager
// controls Windows services, so there is no child process tree to reconcile.
func stopProcessesUnderApp(string, time.Duration, time.Duration) (int, error) {
	return 0, nil
}
