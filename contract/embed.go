package contract

import (
	"archive/zip"
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sync"
)

const (
	// Version is the newest contract version.
	Version = "2.0.0"
	// VersionV1 is the frozen v1 contract version.
	VersionV1 = "1.10.0"

	V1 = "v1"
	V2 = "v2"
)

//go:embed v1/schema.json v1/template.json v1/superwisdom.deploy.schema.json v1/superwisdom.deploy.template.json v1/winsw-template.xml v1/openapi.json v1/README.md v1/version
//go:embed v2/schema.json v2/template.json v2/superwisdom.deploy.schema.json v2/superwisdom.deploy.template.json v2/openapi.json v2/README.md v2/version
var FS embed.FS

var (
	zipMu    sync.Mutex
	zipCache = make(map[string]*zipResult)
)

type zipResult struct {
	once  sync.Once
	bytes []byte
	err   error
}

// Versions lists the contract namespaces served by the panel.
func Versions() []string {
	return []string{V1, V2}
}

// Files returns the downloadable files of one contract version.
func Files(version string) []string {
	switch version {
	case V2:
		return []string{
			"README.md",
			"superwisdom.deploy.schema.json",
			"superwisdom.deploy.template.json",
			"openapi.json",
			"schema.json",
			"template.json",
			"version",
		}
	default:
		return []string{
			"README.md",
			"superwisdom.deploy.schema.json",
			"superwisdom.deploy.template.json",
			"openapi.json",
			"schema.json",
			"template.json",
			"version",
			"winsw-template.xml",
		}
	}
}

// TemplateZip builds (and caches) the download bundle for one contract version.
func TemplateZip(version string) ([]byte, error) {
	if !knownVersion(version) {
		return nil, fmt.Errorf("unknown contract version %q", version)
	}
	zipMu.Lock()
	result := zipCache[version]
	if result == nil {
		result = &zipResult{}
		zipCache[version] = result
	}
	zipMu.Unlock()

	result.once.Do(func() {
		result.bytes, result.err = buildZip(version)
	})
	return result.bytes, result.err
}

func knownVersion(version string) bool {
	return version == V1 || version == V2
}

func buildZip(version string) ([]byte, error) {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, name := range Files(version) {
		data, err := fs.ReadFile(FS, path.Join(version, name))
		if err != nil {
			return nil, fmt.Errorf("read contract file %s/%s: %w", version, name, err)
		}
		header := &zip.FileHeader{
			Name:   "superwisdom-contract-" + version + "/" + name,
			Method: zip.Deflate,
		}
		header.SetMode(0o644)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return nil, fmt.Errorf("create zip entry %s: %w", name, err)
		}
		if _, err := entry.Write(data); err != nil {
			return nil, fmt.Errorf("write zip entry %s: %w", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("finish contract zip: %w", err)
	}
	return buffer.Bytes(), nil
}
