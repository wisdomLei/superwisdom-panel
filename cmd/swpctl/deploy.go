package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/deploy"
)

const deployConfigName = "superwisdom.deploy.json"

type deploymentCLIConfig struct {
	project   string
	release   string
	out       string
	server    string
	tokenFile string
	caFile    string
	dryRun    bool
}

type remoteError struct {
	Error      string      `json:"error"`
	Code       string      `json:"code"`
	Deployment *deploy.Job `json:"deployment,omitempty"`
}

func commandPackage(args []string) error {
	flags := flag.NewFlagSet("package", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	var cfg deploymentCLIConfig
	flags.StringVar(&cfg.project, "project", ".", "project directory containing superwisdom.deploy.json")
	flags.StringVar(&cfg.release, "release", deployConfigName, "deployment descriptor")
	flags.StringVar(&cfg.out, "out", "", "output zip path; defaults to .superwisdom/<id>-<version>.zip")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 {
		return errors.New("package does not accept positional arguments")
	}
	release, projectRoot, err := loadDeploymentConfig(cfg.project, cfg.release)
	if err != nil {
		return err
	}
	output := cfg.out
	if strings.TrimSpace(output) == "" {
		output = defaultPackagePath(projectRoot, release)
	}
	info, err := deploy.CreatePackage(release, projectRoot, output)
	if err != nil {
		return err
	}
	printPackageInfo(info, output)
	return nil
}

func commandDeploy(args []string) error {
	flags := flag.NewFlagSet("deploy", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	var cfg deploymentCLIConfig
	flags.StringVar(&cfg.project, "project", ".", "project directory containing superwisdom.deploy.json")
	flags.StringVar(&cfg.release, "release", deployConfigName, "deployment descriptor")
	flags.StringVar(&cfg.out, "out", "", "package output path; defaults to .superwisdom/<id>-<version>.zip")
	flags.StringVar(&cfg.server, "server", os.Getenv("SWP_DEPLOY_SERVER"), "SuperWisdom HTTPS base URL")
	flags.StringVar(&cfg.tokenFile, "token-file", envString("SWP_DEPLOY_TOKEN_FILE"), "file containing the deployment token")
	flags.StringVar(&cfg.caFile, "ca", "", "optional PEM CA certificate for the SuperWisdom HTTPS endpoint")
	flags.BoolVar(&cfg.dryRun, "dry-run", false, "build and validate locally without uploading")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 {
		return errors.New("deploy does not accept positional arguments")
	}
	release, projectRoot, err := loadDeploymentConfig(cfg.project, cfg.release)
	if err != nil {
		return err
	}
	output := cfg.out
	if strings.TrimSpace(output) == "" {
		output = defaultPackagePath(projectRoot, release)
	}
	info, err := deploy.BuildProject(release, projectRoot, output, os.Stdout, os.Stderr)
	if err != nil {
		return err
	}
	printPackageInfo(info, output)
	if cfg.dryRun {
		fmt.Println("Dry run complete; package was not uploaded.")
		return nil
	}
	baseURL, err := validateSuperWisdomURL(cfg.server)
	if err != nil {
		return err
	}
	token, err := readDeploymentToken(cfg.tokenFile)
	if err != nil {
		return err
	}
	client, err := deploymentHTTPClient(cfg.caFile)
	if err != nil {
		return err
	}
	job, err := uploadDeployment(client, baseURL, token, info, output)
	if err != nil {
		return err
	}
	fmt.Printf("Uploaded deployment job %s\n  status: %s\n  approval: log in to SuperWisdom panel and review the pending deployment\n",
		job.ID, job.Status)
	return nil
}

func commandDeployment(args []string) error {
	flags := flag.NewFlagSet("deployment", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	var cfg deploymentCLIConfig
	serviceID := flags.String("service", "", "service ID bound to the deployment token (required)")
	jobID := flags.String("job", "", "deployment job ID (required)")
	flags.StringVar(&cfg.server, "server", os.Getenv("SWP_DEPLOY_SERVER"), "SuperWisdom HTTPS base URL")
	flags.StringVar(&cfg.tokenFile, "token-file", envString("SWP_DEPLOY_TOKEN_FILE"), "file containing the deployment token")
	flags.StringVar(&cfg.caFile, "ca", "", "optional PEM CA certificate for the SuperWisdom HTTPS endpoint")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 {
		return errors.New("deployment does not accept positional arguments")
	}
	*serviceID = strings.ToLower(strings.TrimSpace(*serviceID))
	*jobID = strings.TrimSpace(*jobID)
	if *serviceID == "" || *jobID == "" {
		return errors.New("-service and -job are required")
	}
	baseURL, err := validateSuperWisdomURL(cfg.server)
	if err != nil {
		return err
	}
	token, err := readDeploymentToken(cfg.tokenFile)
	if err != nil {
		return err
	}
	client, err := deploymentHTTPClient(cfg.caFile)
	if err != nil {
		return err
	}
	target := baseURL + "/api/agent/deployments/" + url.PathEscape(*jobID)
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-SuperWisdom-Service-ID", *serviceID)
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("query deployment: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return decodeRemoteError(response)
	}
	var job deploy.Job
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&job); err != nil {
		return fmt.Errorf("decode deployment response: %w", err)
	}
	printDeploymentJob(job)
	return nil
}

func loadDeploymentConfig(project, releaseFile string) (deploy.Release, string, error) {
	projectRoot, err := filepath.Abs(strings.TrimSpace(project))
	if err != nil {
		return deploy.Release{}, "", fmt.Errorf("resolve project directory: %w", err)
	}
	info, err := os.Stat(projectRoot)
	if err != nil {
		return deploy.Release{}, "", fmt.Errorf("inspect project directory: %w", err)
	}
	if !info.IsDir() {
		return deploy.Release{}, "", errors.New("project path is not a directory")
	}
	releasePath := strings.TrimSpace(releaseFile)
	if !filepath.IsAbs(releasePath) {
		releasePath = filepath.Join(projectRoot, releasePath)
	}
	releaseInfo, err := os.Stat(releasePath)
	if err != nil {
		return deploy.Release{}, "", fmt.Errorf("inspect %s: %w", deployConfigName, err)
	}
	if !releaseInfo.Mode().IsRegular() || releaseInfo.Size() > 1<<20 {
		return deploy.Release{}, "", fmt.Errorf("%s must be a regular file no larger than 1 MiB", deployConfigName)
	}
	data, err := os.ReadFile(releasePath)
	if err != nil {
		return deploy.Release{}, "", fmt.Errorf("read %s: %w", deployConfigName, err)
	}
	release, err := deploy.ParseRelease(data, true)
	if err != nil {
		return deploy.Release{}, "", fmt.Errorf("%s: %w", releasePath, err)
	}
	return release, projectRoot, nil
}

func defaultPackagePath(projectRoot string, release deploy.Release) string {
	return filepath.Join(projectRoot, ".superwisdom", release.ID+"-"+release.Version+".zip")
}

func printPackageInfo(info deploy.PackageInfo, path string) {
	fmt.Printf("Package %s\n  service: %s\n  version: %s\n  bytes:   %d\n  sha256:  %s\n",
		path, info.Release.ID, info.Release.Version, info.Size, info.Hash)
}

func uploadDeployment(
	client *http.Client,
	baseURL, token string,
	info deploy.PackageInfo,
	packagePath string,
) (deploy.Job, error) {
	file, err := os.Open(packagePath)
	if err != nil {
		return deploy.Job{}, fmt.Errorf("open package: %w", err)
	}
	defer file.Close()
	request, err := http.NewRequest(http.MethodPost, baseURL+"/api/agent/deployments", file)
	if err != nil {
		return deploy.Job{}, err
	}
	request.ContentLength = info.Size
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-SuperWisdom-Service-ID", info.Release.ID)
	request.Header.Set("X-SuperWisdom-Package-SHA256", info.Hash)
	request.Header.Set("Content-Type", "application/zip")
	response, err := client.Do(request)
	if err != nil {
		return deploy.Job{}, fmt.Errorf("upload deployment: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return deploy.Job{}, decodeRemoteError(response)
	}
	var job deploy.Job
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&job); err != nil {
		return deploy.Job{}, fmt.Errorf("decode upload response: %w", err)
	}
	return job, nil
}

func decodeRemoteError(response *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	var payload remoteError
	if json.Unmarshal(data, &payload) == nil && payload.Error != "" {
		code := payload.Code
		if code == "" {
			code = "remote_error"
		}
		return fmt.Errorf("SuperWisdom rejected the request (%s): %s", code, payload.Error)
	}
	return fmt.Errorf("SuperWisdom returned HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(data)))
}

func readDeploymentToken(path string) (string, error) {
	var value string
	if strings.TrimSpace(path) != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read deployment token file: %w", err)
		}
		if len(data) > 4096 {
			return "", errors.New("deployment token file is unexpectedly large")
		}
		value = strings.TrimSpace(string(data))
	} else {
		value = strings.TrimSpace(os.Getenv("SWP_DEPLOY_TOKEN"))
	}
	if value == "" {
		return "", errors.New("deployment token is required; use -token-file or SWP_DEPLOY_TOKEN")
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("deployment token contains invalid characters")
	}
	return value, nil
}

func validateSuperWisdomURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("-server or SWP_DEPLOY_SERVER is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", errors.New("SuperWisdom server URL is invalid")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", errors.New("SuperWisdom server URL must use HTTPS")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("SuperWisdom server URL must not contain credentials, a query, or a fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func deploymentHTTPClient(caFile string) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if strings.TrimSpace(caFile) != "" {
		data, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read CA certificate: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(data) {
			return nil, errors.New("CA file does not contain a valid PEM certificate")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Transport: transport, Timeout: 15 * time.Minute}, nil
}

func printDeploymentJob(job deploy.Job) {
	fmt.Printf("Deployment %s\n  service: %s\n  version: %s\n  status:  %s\n",
		job.ID, job.ServiceID, job.Version, job.Status)
	if job.StartedAt != nil && job.CompletedAt != nil {
		fmt.Printf("  elapsed: %s\n", job.CompletedAt.Sub(*job.StartedAt).Round(time.Second))
	}
	for _, step := range job.Steps {
		message := ""
		if step.Message != "" {
			message = "  " + step.Message
		}
		fmt.Printf("  %-18s %-12s%s\n", step.Name, step.Status, message)
	}
	if job.Error != "" {
		fmt.Printf("Error: %s\n", job.Error)
	}
	if job.Warning != "" {
		fmt.Printf("Warning: %s\n", job.Warning)
	}
}

func envString(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}
