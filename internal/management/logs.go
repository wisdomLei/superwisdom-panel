package management

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wisdomLei/superwisdom-panel/internal/manifest"
)

const (
	maxLogFiles   = 200
	maxLogDepth   = 3
	maxLogBytes   = 512 << 10
	maxLogLines   = 300
	logReadBuffer = maxLogBytes + 1
)

var logExtensions = map[string]struct{}{
	".err":   {},
	".jsonl": {},
	".log":   {},
	".out":   {},
	".txt":   {},
}

// Logs returns a bounded, read-only view of one declared log directory.
func (m *Manager) Logs(ctx context.Context, id, file string) (LogsPage, error) {
	item, _, err := m.loadManifest(id)
	if err != nil {
		return LogsPage{}, err
	}
	root, err := logDirectory(item)
	if err != nil {
		return LogsPage{}, err
	}

	page := LogsPage{
		ID:    item.ID,
		Files: make([]LogFile, 0),
	}
	files, filesTruncated, err := collectLogFiles(ctx, root)
	if err != nil {
		return LogsPage{}, err
	}
	page.Files = files
	page.FilesTruncated = filesTruncated

	requested := ""
	if strings.TrimSpace(file) != "" {
		requested, err = normalizeRequestedLogFile(file)
		if err != nil {
			return LogsPage{}, newError("unsafe_log_path", "日志文件路径不安全", err)
		}
	}

	if len(files) == 0 {
		// Validate an explicitly requested file even when the directory has no
		// listable entries, so a symlink cannot be read by naming it directly.
		if requested != "" {
			if _, err := selectableLogFile(root, requested); err != nil {
				return LogsPage{}, err
			}
		}
		return page, nil
	}

	selected := requested
	if selected != "" {
		available, err := selectableLogFile(root, selected)
		if err != nil {
			return LogsPage{}, err
		}
		if !available {
			selected = ""
		}
	}
	if selected == "" {
		selected = files[0].Path
	}

	content, truncated, err := readLogTail(filepath.Join(root, filepath.FromSlash(selected)))
	if errors.Is(err, os.ErrNotExist) {
		files, filesTruncated, collectErr := collectLogFiles(ctx, root)
		if collectErr != nil {
			return LogsPage{}, collectErr
		}
		page.Files = files
		page.FilesTruncated = filesTruncated
		if len(files) == 0 {
			return page, nil
		}
		selected = files[0].Path
		content, truncated, err = readLogTail(filepath.Join(root, filepath.FromSlash(selected)))
	}
	if err != nil {
		return LogsPage{}, err
	}
	page.Selected = selected
	page.Content = content
	page.Truncated = truncated
	return page, nil
}

func logDirectory(item manifest.Manifest) (string, error) {
	if item.Management == nil || item.Management.Logs == nil {
		return "", newError("logs_not_configured", "该服务未声明日志目录", nil)
	}
	project, problem := cleanLocalPath(item.Management.Directory, false)
	if problem != "" {
		return "", newError("logs_unavailable", "项目目录配置不安全", errors.New(problem))
	}
	relative, err := normalizeRelativePath(item.Management.Logs.Directory)
	if err != nil {
		return "", newError("logs_unavailable", "日志目录配置不安全", err)
	}
	root := filepath.Join(project, filepath.FromSlash(relative))
	if !pathWithin(root, project) {
		return "", newError("logs_unavailable", "日志目录不在项目目录内", nil)
	}
	reparse, err := pathHasReparsePoint(root)
	if err != nil {
		return "", newError("logs_unavailable", "无法检查日志目录", err)
	}
	if reparse {
		return "", newError("unsafe_log_path", "日志目录包含重解析点", nil)
	}
	info, err := os.Stat(root)
	switch {
	case err == nil && !info.IsDir():
		return "", newError("logs_unavailable", "声明的日志路径不是目录", nil)
	case err == nil:
		return root, nil
	case errors.Is(err, os.ErrNotExist):
		return root, nil
	default:
		return "", newError("logs_unavailable", "无法读取日志目录", err)
	}
}

func collectLogFiles(ctx context.Context, root string) ([]LogFile, bool, error) {
	info, err := os.Stat(root)
	if errors.Is(err, os.ErrNotExist) {
		return []LogFile{}, false, nil
	}
	if err != nil {
		return nil, false, newError("logs_unavailable", "无法读取日志目录", err)
	}
	if !info.IsDir() {
		return []LogFile{}, false, nil
	}

	files := make([]LogFile, 0, 16)
	truncated := false
	var walk func(string, string, int) error
	walk = func(directory, relative string, depth int) error {
		entries, err := os.ReadDir(directory)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			path := filepath.Join(directory, entry.Name())
			if entryIsReparsePoint(path) {
				continue
			}
			childRelative := entry.Name()
			if relative != "" {
				childRelative = relative + "/" + entry.Name()
			}
			if entry.IsDir() {
				if depth < maxLogDepth {
					if err := walk(path, childRelative, depth+1); err != nil {
						return err
					}
				}
				continue
			}
			if !isLogFileName(entry.Name()) {
				continue
			}
			info, err := entry.Info()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			files = append(files, LogFile{
				Path:       childRelative,
				Size:       info.Size(),
				ModifiedAt: info.ModTime().UTC(),
			})
			if len(files) > maxLogFiles {
				truncated = true
				sortLogFiles(files)
				files = files[:maxLogFiles]
			}
		}
		return nil
	}
	if err := walk(root, "", 0); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, false, err
		}
		return nil, false, newError("logs_unavailable", "无法枚举日志文件", err)
	}
	sortLogFiles(files)
	return files, truncated, nil
}

func sortLogFiles(files []LogFile) {
	sort.Slice(files, func(left, right int) bool {
		if files[left].ModifiedAt.Equal(files[right].ModifiedAt) {
			return files[left].Path < files[right].Path
		}
		return files[left].ModifiedAt.After(files[right].ModifiedAt)
	})
}

func selectableLogFile(root, relative string) (bool, error) {
	if !isLogFileName(relative) {
		return false, newError("unsafe_log_path", "日志文件类型不受支持", nil)
	}
	path := filepath.Join(root, filepath.FromSlash(relative))
	if !pathWithin(path, root) {
		return false, newError("unsafe_log_path", "日志文件路径不在日志目录内", nil)
	}
	reparse, err := pathHasReparsePoint(path)
	if err != nil {
		return false, newError("logs_unavailable", "无法检查日志文件", err)
	}
	if reparse {
		return false, newError("unsafe_log_path", "日志文件包含重解析点", nil)
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, newError("logs_unavailable", "无法读取日志文件", err)
	}
	if !info.Mode().IsRegular() {
		return false, newError("unsafe_log_path", "日志路径不是普通文件", nil)
	}
	return true, nil
}

func normalizeRequestedLogFile(raw string) (string, error) {
	relative, err := normalizeRelativePath(raw)
	if err != nil {
		return "", err
	}
	if len(strings.Split(relative, "/")) > maxLogDepth+1 {
		return "", errors.New("日志文件超过最大目录深度")
	}
	if !isLogFileName(relative) {
		return "", errors.New("日志文件类型不受支持")
	}
	return relative, nil
}

func normalizeRelativePath(raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return "", errors.New("路径不能为空或包含首尾空白")
	}
	if strings.Contains(raw, ":") {
		return "", errors.New("路径不能包含盘符或数据流分隔符")
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`) {
		return "", errors.New("路径不能是 UNC 或设备路径")
	}
	if strings.HasPrefix(raw, `\`) || strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return "", errors.New("路径必须是项目内相对路径")
	}
	for _, char := range raw {
		if char < 0x20 || char == 0x7f {
			return "", errors.New("路径不能包含控制字符")
		}
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	parts := strings.Split(normalized, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("路径不能包含空段、. 或 ..")
		}
	}
	return normalized, nil
}

func isLogFileName(name string) bool {
	extension := strings.ToLower(filepath.Ext(name))
	_, ok := logExtensions[extension]
	return ok
}

func readLogTail(path string) (string, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, err
		}
		return "", false, newError("logs_unavailable", "无法打开日志文件", err)
	}
	defer file.Close()

	if entryIsReparsePoint(path) {
		return "", false, newError("unsafe_log_path", "日志文件包含重解析点", nil)
	}
	if reparse, checkErr := pathHasReparsePoint(path); checkErr != nil {
		return "", false, newError("logs_unavailable", "无法复查日志文件路径", checkErr)
	} else if reparse {
		return "", false, newError("unsafe_log_path", "日志文件路径包含重解析点", nil)
	}
	info, err := file.Stat()
	if err != nil {
		return "", false, newError("logs_unavailable", "无法读取日志文件信息", err)
	}
	if !info.Mode().IsRegular() {
		return "", false, newError("unsafe_log_path", "日志路径不是普通文件", nil)
	}

	truncated := info.Size() > maxLogBytes
	if truncated {
		if _, err := file.Seek(info.Size()-maxLogBytes, io.SeekStart); err != nil {
			return "", false, newError("logs_unavailable", "无法定位日志末尾", err)
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, logReadBuffer))
	if err != nil {
		return "", false, newError("logs_unavailable", "无法读取日志内容", err)
	}
	if len(data) > maxLogBytes {
		data = data[:maxLogBytes]
		truncated = true
	}
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	if truncated {
		if newline := strings.IndexByte(text, '\n'); newline >= 0 && newline+1 < len(text) {
			text = text[newline+1:]
		}
	}
	text, linesTruncated := limitLogLines(text, maxLogLines)
	return text, truncated || linesTruncated, nil
}

func limitLogLines(text string, limit int) (string, bool) {
	if text == "" || limit <= 0 {
		return text, false
	}
	trailingNewline := strings.HasSuffix(text, "\n")
	body := text
	if trailingNewline {
		body = strings.TrimSuffix(body, "\n")
	}
	lines := strings.Split(body, "\n")
	if len(lines) <= limit {
		return text, false
	}
	body = strings.Join(lines[len(lines)-limit:], "\n")
	if trailingNewline {
		body += "\n"
	}
	return body, true
}
