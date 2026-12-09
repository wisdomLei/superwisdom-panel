package deploy

import (
	"path/filepath"
	"strings"
)

// serviceOwnershipTargets lists the paths a service-ownership pass should
// chown. Paths in walk are processed recursively; paths in shallow only get
// their own entry changed.
//
// A first install walks the whole install root once. An upgrade walks only the
// directories it replaced, plus the data path chain it may have created, so
// existing data/ and backups/ trees are never traversed on upgrade.
func serviceOwnershipTargets(root string, firstInstall bool, dataDirectories []string) (walk, shallow []string) {
	if firstInstall {
		return []string{root}, nil
	}
	for _, name := range []string{"app", "releases", "config", "logs", "service"} {
		walk = append(walk, filepath.Join(root, name))
	}
	dataRoot := filepath.Join(root, "data")
	shallow = append(shallow, dataRoot)
	for _, declared := range dataDirectories {
		relative := cleanRelative(declared)
		if relative == "" || relative == "." {
			continue
		}
		current := dataRoot
		for _, part := range strings.Split(relative, "/") {
			current = filepath.Join(current, part)
			shallow = append(shallow, current)
		}
	}
	return walk, shallow
}
