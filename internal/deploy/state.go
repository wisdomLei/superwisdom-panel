package deploy

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/ingress"
)

const stateFileVersion = 1

type jobRecord struct {
	Job
	PackagePath         string          `json:"packagePath"`
	PreviousHealth      string          `json:"previousHealth,omitempty"`
	PreviousTarget      string          `json:"previousTarget,omitempty"`
	PreviousDirectory   string          `json:"previousDirectory,omitempty"`
	OriginalRunning     bool            `json:"originalRunning,omitempty"`
	AppBackupPath       string          `json:"appBackupPath,omitempty"`
	ServiceConfigBackup string          `json:"serviceConfigBackup,omitempty"`
	BackupPath          string          `json:"backupPath,omitempty"`
	BackedUpDirectories []string        `json:"backedUpDirectories,omitempty"`
	MutationStarted     bool            `json:"mutationStarted,omitempty"`
	LayoutCreated       bool            `json:"layoutCreated,omitempty"`
	IngressChange       *ingress.Change `json:"ingressChange,omitempty"`
}

type jobsFile struct {
	Version int                   `json:"version"`
	Jobs    map[string]*jobRecord `json:"jobs"`
}

type tokenRecord struct {
	Token
	Hash string `json:"hash"`
}

type tokensFile struct {
	Version int           `json:"version"`
	Tokens  []tokenRecord `json:"tokens"`
}

func loadJobs(path string) (map[string]*jobRecord, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]*jobRecord), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read deployment state: %w", err)
	}
	var state jobsFile
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("decode deployment state: %w", err)
	}
	if state.Version != stateFileVersion {
		return nil, fmt.Errorf("unsupported deployment state version %d", state.Version)
	}
	if state.Jobs == nil {
		state.Jobs = make(map[string]*jobRecord)
	}
	return state.Jobs, nil
}

func saveJobs(path string, jobs map[string]*jobRecord) error {
	state := jobsFile{Version: stateFileVersion, Jobs: jobs}
	return writeJSONAtomic(path, state)
}

func loadTokens(path string) ([]tokenRecord, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read deployment tokens: %w", err)
	}
	var state tokensFile
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("decode deployment tokens: %w", err)
	}
	if state.Version != stateFileVersion {
		return nil, fmt.Errorf("unsupported deployment token version %d", state.Version)
	}
	return state.Tokens, nil
}

func saveTokens(path string, tokens []tokenRecord) error {
	state := tokensFile{Version: stateFileVersion, Tokens: tokens}
	return writeJSONAtomic(path, state)
}

func writeJSONAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return atomicReplace(tempName, path)
}

func newJobID(now time.Time) (string, error) {
	buffer := make([]byte, 4)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return "dep-" + now.UTC().Format("20060102-150405") + "-" +
		strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buffer)), nil
}

func newToken() (value, id, hash string, err error) {
	buffer := make([]byte, 32)
	if _, err = rand.Read(buffer); err != nil {
		return "", "", "", err
	}
	value = "superwisdom_dep_" + base64.RawURLEncoding.EncodeToString(buffer)
	idBuffer := make([]byte, 8)
	if _, err = rand.Read(idBuffer); err != nil {
		return "", "", "", err
	}
	id = "tok-" + hex.EncodeToString(idBuffer)
	hash = tokenHash(value)
	return value, id, hash, nil
}

func tokenHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func hashMatches(expected, actual string) bool {
	expectedBytes, expectedErr := hex.DecodeString(strings.TrimSpace(expected))
	actualBytes, actualErr := hex.DecodeString(strings.TrimSpace(actual))
	if expectedErr != nil || actualErr != nil || len(expectedBytes) != sha256.Size || len(actualBytes) != sha256.Size {
		return false
	}
	return subtle.ConstantTimeCompare(expectedBytes, actualBytes) == 1
}

func activeToken(record tokenRecord, now time.Time) bool {
	return record.RevokedAt == nil && now.Before(record.ExpiresAt)
}

func sortJobs(records map[string]*jobRecord) []Job {
	jobs := make([]Job, 0, len(records))
	for _, record := range records {
		jobs = append(jobs, cloneJob(record.Job))
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].UploadedAt.Equal(jobs[j].UploadedAt) {
			return jobs[i].ID > jobs[j].ID
		}
		return jobs[i].UploadedAt.After(jobs[j].UploadedAt)
	})
	return jobs
}

func copyStringSlice(values []string) []string {
	return append([]string(nil), values...)
}
