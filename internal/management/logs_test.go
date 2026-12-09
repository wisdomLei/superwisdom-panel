package management

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func configureLogs(t *testing.T, f *fixture, directory string) {
	t.Helper()
	writeManifest(t, f.servicesDir, "sample-app", f.project, true, "SuperWisdom.SampleApp")
	path := filepath.Join(f.servicesDir, "sample-app.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	payload["management"].(map[string]any)["logs"] = map[string]any{"directory": directory}
	data, err = json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeLog(t *testing.T, path, content string, modified time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
}

func TestInfoDeclaresLogs(t *testing.T) {
	f := newFixture(t)
	info, err := f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.Logs.Declared {
		t.Fatal("logs declared without management.logs")
	}

	configureLogs(t, f, "logs")
	info, err = f.manager.Info(context.Background(), "sample-app", false)
	if err != nil {
		t.Fatalf("Info(logs) error = %v", err)
	}
	if !info.Logs.Declared {
		t.Fatal("logs declaration was not reported")
	}
}

func TestLogsListsLatestAndPreservesSelection(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	logRoot := filepath.Join(f.project, "logs")
	writeLog(t, filepath.Join(logRoot, "winsw", "old.err.log"), "old line\n", base)
	writeLog(t, filepath.Join(logRoot, "latest.log"), "latest line\n", base.Add(time.Minute))
	writeLog(t, filepath.Join(logRoot, "ignored.bin"), "not a log", base.Add(2*time.Minute))

	page, err := f.manager.Logs(context.Background(), "sample-app", "")
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	if len(page.Files) != 2 {
		t.Fatalf("files = %#v", page.Files)
	}
	if page.Files[0].Path != "latest.log" ||
		page.Files[0].Size != int64(len("latest line\n")) ||
		page.Files[1].Path != "winsw/old.err.log" {
		t.Fatalf("files = %#v", page.Files)
	}
	if page.Selected != "latest.log" || page.Content != "latest line\n" || page.Truncated {
		t.Fatalf("default page = %#v", page)
	}

	page, err = f.manager.Logs(context.Background(), "sample-app", `winsw\old.err.log`)
	if err != nil {
		t.Fatalf("Logs(selection) error = %v", err)
	}
	if page.Selected != "winsw/old.err.log" || page.Content != "old line\n" {
		t.Fatalf("selected page = %#v", page)
	}
}

func TestLogsRotatedSelectionFallsBackToLatest(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	logRoot := filepath.Join(f.project, "logs")
	first := filepath.Join(logRoot, "first.log")
	writeLog(t, first, "first\n", base)
	writeLog(t, filepath.Join(logRoot, "second.log"), "second\n", base.Add(time.Minute))

	page, err := f.manager.Logs(context.Background(), "sample-app", "first.log")
	if err != nil || page.Selected != "first.log" {
		t.Fatalf("initial page = %#v, error = %v", page, err)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	page, err = f.manager.Logs(context.Background(), "sample-app", "first.log")
	if err != nil {
		t.Fatalf("Logs(rotated) error = %v", err)
	}
	if page.Selected != "second.log" || page.Content != "second\n" || len(page.Files) != 1 {
		t.Fatalf("rotated page = %#v", page)
	}
}

func TestLogsMissingOrEmptyDirectory(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	page, err := f.manager.Logs(context.Background(), "sample-app", "")
	if err != nil {
		t.Fatalf("Logs(missing) error = %v", err)
	}
	if len(page.Files) != 0 || page.Selected != "" || page.Content != "" {
		t.Fatalf("missing page = %#v", page)
	}

	if err := os.MkdirAll(filepath.Join(f.project, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	page, err = f.manager.Logs(context.Background(), "sample-app", "")
	if err != nil {
		t.Fatalf("Logs(empty) error = %v", err)
	}
	if len(page.Files) != 0 || page.Selected != "" || page.Content != "" {
		t.Fatalf("empty page = %#v", page)
	}
}

func TestLogsRequiresDeclaration(t *testing.T) {
	f := newFixture(t)
	_, err := f.manager.Logs(context.Background(), "sample-app", "")
	if err == nil {
		t.Fatal("Logs() error = nil")
	}
	if code := operationError(t, err).Code; code != "logs_not_configured" {
		t.Fatalf("error code = %q", code)
	}
}

func TestLogsRejectsUnsafeSelections(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	writeLog(t, filepath.Join(f.project, "logs", "safe.log"), "safe\n", time.Now())

	for _, file := range []string{
		"../secret.log",
		`logs\..\secret.log`,
		`C:\secret.log`,
		`C:secret.log`,
		`\\server\share\secret.log`,
		`\absolute.log`,
		`/absolute.log`,
		`log:stream`,
		`a//b.log`,
		`a/./b.log`,
		`secret.bin`,
		`a/b/c/d/too-deep.log`,
	} {
		t.Run(file, func(t *testing.T) {
			_, err := f.manager.Logs(context.Background(), "sample-app", file)
			if err == nil {
				t.Fatal("Logs() error = nil")
			}
			if code := operationError(t, err).Code; code != "unsafe_log_path" {
				t.Fatalf("error code = %q, error = %v", code, err)
			}
		})
	}
}

func TestLogsLimitsDepthAndFileCount(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	logRoot := filepath.Join(f.project, "logs")
	writeLog(t, filepath.Join(logRoot, "a", "b", "c", "deep.log"), "deep\n", base)
	writeLog(t, filepath.Join(logRoot, "a", "b", "c", "d", "too-deep.log"), "deep\n", base)
	for index := 0; index < 205; index++ {
		path := filepath.Join(logRoot, fmt.Sprintf("file-%03d.log", index))
		writeLog(t, path, "line\n", base.Add(time.Duration(index)*time.Second))
	}

	page, err := f.manager.Logs(context.Background(), "sample-app", "")
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	if len(page.Files) != maxLogFiles || !page.FilesTruncated {
		t.Fatalf("file count = %d, truncated = %v", len(page.Files), page.FilesTruncated)
	}
	if page.Files[0].Path != "file-204.log" {
		t.Fatalf("latest file = %q", page.Files[0].Path)
	}
	for _, file := range page.Files {
		if file.Path == "a/b/c/deep.log" || strings.Contains(file.Path, "too-deep") {
			t.Fatalf("unexpected bounded file = %q", file.Path)
		}
	}

	deepOnly := newFixture(t)
	configureLogs(t, deepOnly, "logs")
	writeLog(
		t,
		filepath.Join(deepOnly.project, "logs", "a", "b", "c", "deep.log"),
		"deep\n",
		base,
	)
	writeLog(
		t,
		filepath.Join(deepOnly.project, "logs", "a", "b", "c", "d", "too-deep.log"),
		"too deep\n",
		base.Add(time.Minute),
	)
	page, err = deepOnly.manager.Logs(context.Background(), "sample-app", "")
	if err != nil {
		t.Fatalf("Logs(depth) error = %v", err)
	}
	if len(page.Files) != 1 || page.Files[0].Path != "a/b/c/deep.log" {
		t.Fatalf("depth files = %#v", page.Files)
	}
}

func TestLogsTruncatesLinesAndBytes(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	logRoot := filepath.Join(f.project, "logs")
	var lines strings.Builder
	for index := 0; index < 400; index++ {
		fmt.Fprintf(&lines, "line-%03d\n", index)
	}
	writeLog(t, filepath.Join(logRoot, "lines.log"), lines.String(), time.Now())

	page, err := f.manager.Logs(context.Background(), "sample-app", "lines.log")
	if err != nil {
		t.Fatalf("Logs(lines) error = %v", err)
	}
	if !page.Truncated {
		t.Fatal("line truncation was not reported")
	}
	if strings.Contains(page.Content, "line-099\n") || !strings.Contains(page.Content, "line-100\n") {
		t.Fatalf("line boundary is wrong: %q", page.Content[:min(len(page.Content), 160)])
	}
	if got := strings.Count(page.Content, "\n"); got != 300 {
		t.Fatalf("line count = %d, want 300", got)
	}

	var large strings.Builder
	large.Grow(maxLogBytes + 4096)
	for index := 0; index < 800; index++ {
		fmt.Fprintf(&large, "%04d %s\n", index, strings.Repeat("x", 700))
	}
	writeLog(t, filepath.Join(logRoot, "large.log"), large.String(), time.Now().Add(time.Minute))
	page, err = f.manager.Logs(context.Background(), "sample-app", "large.log")
	if err != nil {
		t.Fatalf("Logs(large) error = %v", err)
	}
	if !page.Truncated || len(page.Content) > maxLogBytes {
		t.Fatalf("large result truncated=%v bytes=%d", page.Truncated, len(page.Content))
	}
	if got := strings.Count(page.Content, "\n"); got > maxLogLines || got == 0 {
		t.Fatalf("large line count = %d", got)
	}
	if strings.Contains(page.Content, "\uFFFD") {
		t.Fatal("valid UTF-8 content was replaced")
	}
}

func TestLogsReplacesInvalidUTF8(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	path := filepath.Join(f.project, "logs", "invalid.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte{0xff, 'o', 'k', '\n'}, 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := f.manager.Logs(context.Background(), "sample-app", "invalid.log")
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	if !strings.HasPrefix(page.Content, "\uFFFDok") {
		t.Fatalf("content = %q", page.Content)
	}
}

func TestLogsSkipsReparsePoints(t *testing.T) {
	f := newFixture(t)
	configureLogs(t, f, "logs")
	logRoot := filepath.Join(f.project, "logs")
	if err := os.MkdirAll(logRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(f.root, "outside.log")
	writeLog(t, outside, "outside\n", time.Now())
	link := filepath.Join(logRoot, "linked.log")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("create symlink: %v", err)
	}

	page, err := f.manager.Logs(context.Background(), "sample-app", "")
	if err != nil {
		t.Fatalf("Logs() error = %v", err)
	}
	if len(page.Files) != 0 {
		t.Fatalf("reparse file was listed: %#v", page.Files)
	}
	_, err = f.manager.Logs(context.Background(), "sample-app", "linked.log")
	if err == nil {
		t.Fatal("Logs(linked) error = nil")
	}
	if code := operationError(t, err).Code; code != "unsafe_log_path" {
		t.Fatalf("error code = %q", code)
	}
}
