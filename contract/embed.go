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

const Version = "1.10.0"

//go:embed v1/schema.json v1/template.json v1/superwisdom.deploy.schema.json v1/superwisdom.deploy.template.json v1/winsw-template.xml v1/openapi.json v1/README.md v1/version
var FS embed.FS

var (
	zipOnce  sync.Once
	zipBytes []byte
	zipErr   error
)

func Files() []string {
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

func TemplateZip() ([]byte, error) {
	zipOnce.Do(func() {
		var buffer bytes.Buffer
		writer := zip.NewWriter(&buffer)
		for _, name := range Files() {
			data, err := fs.ReadFile(FS, path.Join("v1", name))
			if err != nil {
				zipErr = fmt.Errorf("read contract file %s: %w", name, err)
				return
			}
			header := &zip.FileHeader{
				Name:   "superwisdom-contract-v1/" + name,
				Method: zip.Deflate,
			}
			header.SetMode(0o644)
			entry, err := writer.CreateHeader(header)
			if err != nil {
				zipErr = fmt.Errorf("create zip entry %s: %w", name, err)
				return
			}
			if _, err := entry.Write(data); err != nil {
				zipErr = fmt.Errorf("write zip entry %s: %w", name, err)
				return
			}
		}
		if err := writer.Close(); err != nil {
			zipErr = fmt.Errorf("finish contract zip: %w", err)
			return
		}
		zipBytes = buffer.Bytes()
	})
	return zipBytes, zipErr
}
