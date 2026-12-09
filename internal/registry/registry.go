package registry

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/wisdomLei/superwisdom-panel/internal/manifest"
)

const maxServices = 500

type Service struct {
	Manifest manifest.Manifest
	File     string
}

type LoadError struct {
	File    string `json:"file,omitempty"`
	Message string `json:"message"`
}

type Snapshot struct {
	Services []Service
	Errors   []LoadError
}

// LoadDir reads every top-level .json manifest from dir. A malformed manifest
// is reported without preventing other valid services from loading.
func LoadDir(dir string) Snapshot {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return Snapshot{Errors: []LoadError{{Message: "services directory is empty"}}}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		message := fmt.Sprintf("read services directory: %v", err)
		if errors.Is(err, fs.ErrNotExist) {
			message = "services directory does not exist"
		}
		return Snapshot{Errors: []LoadError{{Message: message}}}
	}
	if len(entries) > maxServices*4 {
		return Snapshot{Errors: []LoadError{{Message: "services directory contains too many entries"}}}
	}

	var result Snapshot
	seen := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			result.Errors = append(result.Errors, LoadError{
				File:    entry.Name(),
				Message: "symbolic links are not allowed",
			})
			continue
		}
		if len(result.Services) >= maxServices {
			result.Errors = append(result.Errors, LoadError{
				Message: fmt.Sprintf("at most %d services may be loaded", maxServices),
			})
			break
		}

		path := filepath.Join(dir, entry.Name())
		item, err := loadFile(path)
		if err != nil {
			result.Errors = append(result.Errors, LoadError{File: entry.Name(), Message: err.Error()})
			continue
		}
		expectedName := item.ID + ".json"
		if entry.Name() != expectedName {
			result.Errors = append(result.Errors, LoadError{
				File:    entry.Name(),
				Message: fmt.Sprintf("filename must be %q", expectedName),
			})
			continue
		}
		if previous, ok := seen[item.ID]; ok {
			result.Errors = append(result.Errors, LoadError{
				File:    entry.Name(),
				Message: fmt.Sprintf("duplicate service id %q also found in %s", item.ID, previous),
			})
			continue
		}

		seen[item.ID] = entry.Name()
		result.Services = append(result.Services, Service{
			Manifest: item,
			File:     entry.Name(),
		})
	}

	sort.Slice(result.Services, func(i, j int) bool {
		left, right := result.Services[i].Manifest, result.Services[j].Manifest
		if left.Name != right.Name {
			return strings.ToLower(left.Name) < strings.ToLower(right.Name)
		}
		return left.ID < right.ID
	})
	sort.Slice(result.Errors, func(i, j int) bool {
		return result.Errors[i].File < result.Errors[j].File
	})
	return result
}

func loadFile(path string) (manifest.Manifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("open manifest: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("stat manifest: %w", err)
	}
	if info.Size() > 1<<20 {
		return manifest.Manifest{}, errors.New("manifest exceeds 1 MiB")
	}
	item, err := manifest.Decode(file)
	if err != nil {
		return manifest.Manifest{}, err
	}
	item.Resolve(runtime.GOOS)
	return item, nil
}
