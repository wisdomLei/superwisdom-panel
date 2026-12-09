package deploy

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxReleaseJSONBytes      = 1 << 20
	maxPackageEntries        = 50000
	maxPackageUncompressed   = int64(2 << 30)
	packageManifestName      = "release.json"
	packagePayloadDirectory  = "payload"
	packageOutputMode        = 0o600
	defaultPackagePermission = 0o600
)

type PackageInfo struct {
	Release      Release
	Size         int64
	Hash         string
	Entries      []string
	Uncompressed int64
}

type packageFile struct {
	Absolute string
	Relative string
	Mode     fs.FileMode
	Modified time.Time
}

// BuildProject runs the declared build command on the development machine and
// writes a sanitized release package. The build command is never part of the
// package.
func BuildProject(release Release, projectRoot, outputPath string, stdout, stderr io.Writer) (PackageInfo, error) {
	projectRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return PackageInfo{}, fmt.Errorf("resolve project root: %w", err)
	}
	info, err := os.Stat(projectRoot)
	if err != nil {
		return PackageInfo{}, fmt.Errorf("stat project root: %w", err)
	}
	if !info.IsDir() {
		return PackageInfo{}, errors.New("project root is not a directory")
	}
	release.Normalize()
	if err := release.Validate(true); err != nil {
		return PackageInfo{}, err
	}
	if release.Build == nil {
		return PackageInfo{}, errors.New("build.command is required")
	}
	workingDirectory := projectRoot
	if release.Build.WorkingDirectory != "" && release.Build.WorkingDirectory != "." {
		workingDirectory = filepath.Join(projectRoot, filepath.FromSlash(release.Build.WorkingDirectory))
		if !pathWithin(workingDirectory, projectRoot) {
			return PackageInfo{}, errors.New("build.workingDirectory is outside the project")
		}
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	timeout := time.Duration(BuildTimeout(release)) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	cmd := exec.Command(release.Build.Command, release.Build.Args...)
	cmd.Dir = workingDirectory
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return PackageInfo{}, fmt.Errorf("start build command: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		if err != nil {
			return PackageInfo{}, fmt.Errorf("build command failed: %w", err)
		}
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return PackageInfo{}, fmt.Errorf("build command timed out after %s", timeout)
	}

	return CreatePackage(release, projectRoot, outputPath)
}

// CreatePackage creates release.json + payload/... from the files selected by
// package.include. It does not run any command from the package.
func CreatePackage(release Release, projectRoot, outputPath string) (PackageInfo, error) {
	projectRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return PackageInfo{}, fmt.Errorf("resolve project root: %w", err)
	}
	release.Normalize()
	if err := release.Validate(true); err != nil {
		return PackageInfo{}, err
	}
	files, err := collectPackageFiles(projectRoot, release.Package.Include)
	if err != nil {
		return PackageInfo{}, err
	}
	entrypoints := make(map[string]struct{}, len(files))
	for _, file := range files {
		entrypoints[strings.ToLower(file.Relative)] = struct{}{}
	}
	entrypoint := cleanRelative(release.Service.Entrypoint)
	if _, ok := entrypoints[strings.ToLower(entrypoint)]; !ok {
		return PackageInfo{}, fmt.Errorf("service.entrypoint %q was not selected by package.include", release.Service.Entrypoint)
	}
	if problem := declaredDataOverlap(release.Data.Directories, files); problem != "" {
		return PackageInfo{}, errors.New(problem)
	}
	uncompressed, err := sumFileSizes(files)
	if err != nil {
		return PackageInfo{}, err
	}

	releaseJSON, err := MarshalRelease(release)
	if err != nil {
		return PackageInfo{}, err
	}
	if len(releaseJSON) > maxReleaseJSONBytes {
		return PackageInfo{}, errors.New("sanitized release.json exceeds 1 MiB")
	}

	if strings.TrimSpace(outputPath) == "" {
		return PackageInfo{}, errors.New("output path is required")
	}
	outputPath, err = filepath.Abs(outputPath)
	if err != nil {
		return PackageInfo{}, fmt.Errorf("resolve output path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o750); err != nil {
		return PackageInfo{}, fmt.Errorf("create package output directory: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(outputPath), "."+filepath.Base(outputPath)+".*.tmp")
	if err != nil {
		return PackageInfo{}, fmt.Errorf("create package: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(packageOutputMode); err != nil {
		_ = temp.Close()
		return PackageInfo{}, fmt.Errorf("set package permissions: %w", err)
	}

	hash := sha256.New()
	counting := &countingWriter{writer: io.MultiWriter(temp, hash)}
	limited := &maxWriter{writer: counting, limit: DefaultPackageMaxBytes}
	archive := zip.NewWriter(limited)
	header := &zip.FileHeader{Name: packageManifestName, Method: zip.Deflate}
	header.SetMode(0o600)
	header.SetModTime(time.Unix(0, 0).UTC())
	writer, err := archive.CreateHeader(header)
	if err != nil {
		_ = archive.Close()
		_ = temp.Close()
		return PackageInfo{}, fmt.Errorf("create release.json entry: %w", err)
	}
	if _, err := writer.Write(releaseJSON); err != nil {
		_ = archive.Close()
		_ = temp.Close()
		return PackageInfo{}, fmt.Errorf("write release.json entry: %w", err)
	}

	sort.Slice(files, func(i, j int) bool {
		return strings.ToLower(files[i].Relative) < strings.ToLower(files[j].Relative)
	})
	for _, file := range files {
		entryName := packagePayloadDirectory + "/" + file.Relative
		entryHeader := &zip.FileHeader{Name: entryName, Method: zip.Deflate}
		entryHeader.SetMode(file.Mode.Perm())
		entryHeader.SetModTime(file.Modified.UTC())
		entryWriter, err := archive.CreateHeader(entryHeader)
		if err != nil {
			_ = archive.Close()
			_ = temp.Close()
			return PackageInfo{}, fmt.Errorf("create package entry %s: %w", entryName, err)
		}
		input, err := os.Open(file.Absolute)
		if err != nil {
			_ = archive.Close()
			_ = temp.Close()
			return PackageInfo{}, fmt.Errorf("open package input %s: %w", file.Relative, err)
		}
		_, copyErr := io.Copy(entryWriter, input)
		closeErr := input.Close()
		if copyErr != nil {
			_ = archive.Close()
			_ = temp.Close()
			return PackageInfo{}, fmt.Errorf("write package entry %s: %w", entryName, copyErr)
		}
		if closeErr != nil {
			_ = archive.Close()
			_ = temp.Close()
			return PackageInfo{}, fmt.Errorf("close package input %s: %w", file.Relative, closeErr)
		}
	}
	if err := archive.Close(); err != nil {
		_ = temp.Close()
		return PackageInfo{}, fmt.Errorf("finalize package: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return PackageInfo{}, fmt.Errorf("sync package: %w", err)
	}
	if err := temp.Close(); err != nil {
		return PackageInfo{}, fmt.Errorf("close package: %w", err)
	}
	if limited.exceeded {
		return PackageInfo{}, fmt.Errorf("package exceeds %d bytes", DefaultPackageMaxBytes)
	}

	if err := replacePath(tempName, outputPath); err != nil {
		return PackageInfo{}, fmt.Errorf("store package: %w", err)
	}
	info, err := os.Stat(outputPath)
	if err != nil {
		return PackageInfo{}, fmt.Errorf("stat package: %w", err)
	}
	return PackageInfo{
		Release:      release.Sanitized(),
		Size:         info.Size(),
		Hash:         hex.EncodeToString(hash.Sum(nil)),
		Entries:      packageEntryNames(files),
		Uncompressed: uncompressed,
	}, nil
}

func ValidatePackageFile(packagePath string, maxBytes int64) (PackageInfo, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultPackageMaxBytes
	}
	file, err := os.Open(packagePath)
	if err != nil {
		return PackageInfo{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return PackageInfo{}, err
	}
	if info.Size() <= 0 || info.Size() > maxBytes {
		return PackageInfo{}, fmt.Errorf("package size is outside the allowed range")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return PackageInfo{}, fmt.Errorf("hash package: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return PackageInfo{}, fmt.Errorf("rewind package: %w", err)
	}
	result, err := inspectPackage(file, info.Size())
	if err != nil {
		return PackageInfo{}, err
	}
	result.Size = info.Size()
	result.Hash = hex.EncodeToString(hash.Sum(nil))
	return result, nil
}

func inspectPackage(reader io.ReaderAt, size int64) (PackageInfo, error) {
	archive, err := zip.NewReader(reader, size)
	if err != nil {
		return PackageInfo{}, fmt.Errorf("open zip package: %w", err)
	}
	contents, err := validateArchive(archive)
	if err != nil {
		return PackageInfo{}, err
	}
	var releaseData []byte
	for _, entry := range archive.File {
		name, _ := cleanZIPName(entry.Name)
		if name != packageManifestName {
			continue
		}
		if entry.UncompressedSize64 > maxReleaseJSONBytes {
			return PackageInfo{}, errors.New("release.json exceeds 1 MiB")
		}
		data, err := readZIPEntry(entry, maxReleaseJSONBytes)
		if err != nil {
			return PackageInfo{}, fmt.Errorf("read release.json: %w", err)
		}
		releaseData = data
		break
	}
	if releaseData == nil {
		return PackageInfo{}, errors.New("package is missing release.json")
	}
	release, err := ParseRelease(releaseData, false)
	if err != nil {
		return PackageInfo{}, fmt.Errorf("parse package release.json: %w", err)
	}
	target := strings.ToLower(cleanRelative(release.Service.Entrypoint))
	if _, ok := contents.Entrypoints[target]; !ok {
		return PackageInfo{}, fmt.Errorf("package does not contain service.entrypoint %q", release.Service.Entrypoint)
	}
	if release.Service.WorkingDirectory != "" && release.Service.WorkingDirectory != "." {
		working := strings.ToLower(cleanRelative(release.Service.WorkingDirectory))
		if _, ok := contents.Directories[working]; !ok {
			// A working directory may be created safely during installation.
			if _, fileExists := contents.Entrypoints[working]; fileExists {
				return PackageInfo{}, fmt.Errorf("service.workingDirectory %q is a file", release.Service.WorkingDirectory)
			}
		}
	}
	for _, declared := range release.Data.Directories {
		prefix := strings.ToLower(cleanRelative(declared))
		for _, name := range entrypointsKeyList(contents.Entrypoints) {
			if name == prefix || strings.HasPrefix(name, prefix+"/") {
				return PackageInfo{}, fmt.Errorf("package must not contain declared data directory %q; data is persistent and managed by SuperWisdom", declared)
			}
		}
	}
	sort.Strings(contents.Names)
	return PackageInfo{
		Release:      release,
		Entries:      contents.Names,
		Uncompressed: contents.Uncompressed,
	}, nil
}

type archiveContents struct {
	Names        []string
	Entrypoints  map[string]struct{}
	Directories  map[string]struct{}
	Uncompressed int64
}

// validateArchive applies the same structural checks during inspection and
// extraction. Inspection additionally parses release.json and checks the
// declared payload contract.
func validateArchive(archive *zip.Reader) (archiveContents, error) {
	if len(archive.File) == 0 || len(archive.File) > maxPackageEntries {
		return archiveContents{}, fmt.Errorf("package must contain between 1 and %d entries", maxPackageEntries)
	}
	seen := make(map[string]string, len(archive.File))
	names := make([]string, 0, len(archive.File))
	var uncompressed int64
	entrypoints := make(map[string]struct{})
	directories := make(map[string]struct{})

	for _, entry := range archive.File {
		name, problem := cleanZIPName(entry.Name)
		if problem != "" {
			return archiveContents{}, fmt.Errorf("package entry %q: %s", entry.Name, problem)
		}
		key := strings.ToLower(name)
		if previous, exists := seen[key]; exists {
			return archiveContents{}, fmt.Errorf("duplicate package entry %q (also %q)", name, previous)
		}
		seen[key] = name
		if entry.Flags&0x1 != 0 {
			return archiveContents{}, fmt.Errorf("encrypted package entry %q is not supported", name)
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return archiveContents{}, fmt.Errorf("symbolic link package entry %q is not allowed", name)
		}
		if entry.FileInfo().IsDir() {
			switch {
			case name == packagePayloadDirectory:
			case strings.HasPrefix(name, packagePayloadDirectory+"/"):
				relative := strings.TrimPrefix(name, packagePayloadDirectory+"/")
				directories[strings.ToLower(cleanRelative(relative))] = struct{}{}
			default:
				return archiveContents{}, fmt.Errorf("unexpected package directory %q", name)
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return archiveContents{}, fmt.Errorf("non-regular package entry %q is not allowed", name)
		}
		if entry.UncompressedSize64 > uint64(maxPackageUncompressed) {
			return archiveContents{}, errors.New("package uncompressed size is too large")
		}
		uncompressed += int64(entry.UncompressedSize64)
		if uncompressed > maxPackageUncompressed {
			return archiveContents{}, errors.New("package uncompressed size is too large")
		}
		names = append(names, name)
		switch {
		case name == packageManifestName:
		case strings.HasPrefix(name, packagePayloadDirectory+"/"):
			relative := strings.TrimPrefix(name, packagePayloadDirectory+"/")
			if relative == "" {
				return archiveContents{}, errors.New("payload directory must not be a file")
			}
			entrypoints[strings.ToLower(relative)] = struct{}{}
		default:
			return archiveContents{}, fmt.Errorf("unexpected package entry %q", name)
		}
	}
	return archiveContents{
		Names:        names,
		Entrypoints:  entrypoints,
		Directories:  directories,
		Uncompressed: uncompressed,
	}, nil
}

// ExtractPackage writes payload/... into an empty application directory. The
// package has already been validated, and paths are checked again here so an
// extracted archive can never escape the destination.
func ExtractPackage(packagePath, destination string) error {
	file, err := os.Open(packagePath)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	archive, err := zip.NewReader(file, info.Size())
	if err != nil {
		return err
	}
	if _, err := validateArchive(archive); err != nil {
		return fmt.Errorf("validate package before extraction: %w", err)
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(destination); err == nil {
		if len(entries) != 0 {
			return errors.New("application destination must be empty")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect application destination: %w", err)
	}
	if err := os.MkdirAll(destination, 0o750); err != nil {
		return err
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(destination)
		}
	}()
	var extracted int64
	for _, entry := range archive.File {
		name, problem := cleanZIPName(entry.Name)
		if problem != "" {
			return fmt.Errorf("unsafe package entry %q: %s", entry.Name, problem)
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic link package entry %q is not allowed", name)
		}
		if !strings.HasPrefix(name, packagePayloadDirectory+"/") {
			continue
		}
		relative := strings.TrimPrefix(name, packagePayloadDirectory+"/")
		if relative == "" {
			continue
		}
		target := filepath.Join(destination, filepath.FromSlash(relative))
		if !pathWithinOrEqual(target, destination) {
			return fmt.Errorf("package entry %q escapes the application directory", name)
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o750); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
		reader, err := entry.Open()
		if err != nil {
			return fmt.Errorf("open package entry %q: %w", name, err)
		}
		mode := entry.Mode().Perm()
		if mode == 0 {
			mode = defaultPackagePermission
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			_ = reader.Close()
			return fmt.Errorf("create extracted file %q: %w", relative, err)
		}
		written, copyErr := io.Copy(output, io.LimitReader(reader, maxPackageUncompressed-extracted+1))
		closeOutErr := output.Close()
		closeInErr := reader.Close()
		if copyErr != nil {
			return fmt.Errorf("extract package entry %q: %w", name, copyErr)
		}
		extracted += written
		if extracted > maxPackageUncompressed {
			return errors.New("package uncompressed size is too large")
		}
		if closeOutErr != nil {
			return closeOutErr
		}
		if closeInErr != nil {
			return closeInErr
		}
	}
	success = true
	return nil
}

func collectPackageFiles(projectRoot string, patterns []string) ([]packageFile, error) {
	var files []packageFile
	err := filepath.WalkDir(projectRoot, func(absolute string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if absolute == projectRoot {
			return nil
		}
		relative, err := filepath.Rel(projectRoot, absolute)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if relative == ".git" || strings.HasPrefix(relative, ".git/") ||
			relative == ".superwisdom" || strings.HasPrefix(relative, ".superwisdom/") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entryIsReparsePoint(absolute) {
			if entry.IsDir() {
				return fmt.Errorf("package input %q is a symbolic link or junction", relative)
			}
			return fmt.Errorf("package input %q is a symbolic link", relative)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if !matchesAnyInclude(relative, patterns) {
			return nil
		}
		files = append(files, packageFile{
			Absolute: absolute,
			Relative: relative,
			Mode:     info.Mode(),
			Modified: info.ModTime(),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("select package files: %w", err)
	}
	if len(files) == 0 {
		return nil, errors.New("package.include selected no files")
	}
	return files, nil
}

func matchesAnyInclude(relative string, patterns []string) bool {
	for _, pattern := range patterns {
		if globMatches(pattern, relative) {
			return true
		}
		parts := strings.Split(relative, "/")
		for index := 1; index < len(parts); index++ {
			if globMatches(pattern, strings.Join(parts[:index], "/")) {
				return true
			}
		}
	}
	return false
}

func globMatches(pattern, relative string) bool {
	pattern = strings.TrimSpace(strings.ReplaceAll(pattern, `\`, "/"))
	relative = strings.TrimSpace(strings.ReplaceAll(relative, `\`, "/"))
	if pattern == "" {
		return false
	}
	regex, err := regexp.Compile("(?i)^" + globRegex(pattern) + "$")
	return err == nil && regex.MatchString(relative)
}

func globRegex(pattern string) string {
	var builder strings.Builder
	for index := 0; index < len(pattern); index++ {
		character := pattern[index]
		switch character {
		case '*':
			if index+1 < len(pattern) && pattern[index+1] == '*' {
				index++
				if index+1 < len(pattern) && pattern[index+1] == '/' {
					index++
					builder.WriteString("(?:.*/)?")
				} else {
					builder.WriteString(".*")
				}
			} else {
				builder.WriteString("[^/]*")
			}
		case '?':
			builder.WriteString("[^/]")
		default:
			builder.WriteString(regexp.QuoteMeta(string(character)))
		}
	}
	return builder.String()
}

func cleanZIPName(name string) (string, string) {
	name = strings.ReplaceAll(name, `\`, "/")
	if name == "" || strings.ContainsRune(name, '\x00') {
		return "", "empty or contains NUL"
	}
	if strings.HasPrefix(name, "/") || (len(name) >= 2 && name[1] == ':') {
		return "", "must be relative"
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", "must stay inside the package"
	}
	return clean, ""
}

func cleanRelative(raw string) string {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	return path.Clean(raw)
}

func readZIPEntry(entry *zip.File, limit int64) ([]byte, error) {
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("entry exceeds size limit")
	}
	return data, nil
}

func declaredDataOverlap(directories []string, files []packageFile) string {
	for _, declared := range directories {
		prefix := strings.ToLower(cleanRelative(declared))
		for _, file := range files {
			name := strings.ToLower(file.Relative)
			if name == prefix || strings.HasPrefix(name, prefix+"/") {
				return fmt.Sprintf("package.include selects declared data directory %q; data is persistent and must not be shipped", declared)
			}
		}
	}
	return ""
}

func entrypointsKeyList(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	return result
}

func packageEntryNames(files []packageFile) []string {
	result := make([]string, 0, len(files))
	for _, file := range files {
		result = append(result, packagePayloadDirectory+"/"+file.Relative)
	}
	sort.Strings(result)
	return result
}

func sumFileSizes(files []packageFile) (int64, error) {
	var total int64
	for _, file := range files {
		info, err := os.Stat(file.Absolute)
		if err != nil {
			return 0, fmt.Errorf("stat package input %s: %w", file.Relative, err)
		}
		total += info.Size()
	}
	return total, nil
}

func pathWithinOrEqual(candidate, root string) bool {
	candidate = filepath.Clean(candidate)
	root = filepath.Clean(root)
	if strings.EqualFold(candidate, root) {
		return true
	}
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func pathWithin(candidate, root string) bool {
	candidate = filepath.Clean(candidate)
	root = filepath.Clean(root)
	if strings.EqualFold(candidate, root) {
		return false
	}
	return pathWithinOrEqual(candidate, root)
}

type countingWriter struct {
	writer io.Writer
	bytes  int64
}

func (w *countingWriter) Write(data []byte) (int, error) {
	n, err := w.writer.Write(data)
	w.bytes += int64(n)
	return n, err
}

type maxWriter struct {
	writer   io.Writer
	limit    int64
	written  int64
	exceeded bool
}

func (w *maxWriter) Write(data []byte) (int, error) {
	remaining := w.limit - w.written
	if remaining <= 0 {
		w.exceeded = true
		return 0, fmt.Errorf("package exceeds %d bytes", w.limit)
	}
	if int64(len(data)) > remaining {
		w.exceeded = true
		return 0, fmt.Errorf("package exceeds %d bytes", w.limit)
	}
	n, err := w.writer.Write(data)
	w.written += int64(n)
	return n, err
}

// replacePath is separated for platform-specific atomic replace tests.
var replacePath = func(source, destination string) error {
	return os.Rename(source, destination)
}
