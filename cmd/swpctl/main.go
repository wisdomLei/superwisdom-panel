package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wisdomLei/superwisdom-panel/internal/manifest"
	"github.com/wisdomLei/superwisdom-panel/internal/registry"
	"github.com/wisdomLei/superwisdom-panel/internal/version"
)

const maxManifestSize = 1 << 20

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "swpctl:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return errors.New("a command is required")
	}
	switch args[0] {
	case "init":
		return commandInit(args[1:])
	case "validate":
		return commandValidate(args[1:])
	case "publish":
		return commandPublish(args[1:])
	case "package":
		return commandPackage(args[1:])
	case "deploy":
		return commandDeploy(args[1:])
	case "deployment":
		return commandDeployment(args[1:])
	case "doctor":
		return commandDoctor(args[1:])
	case "version":
		fmt.Printf("swpctl %s (commit %s, built %s)\n", version.Version, version.Commit, version.BuildDate)
		return nil
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `SuperWisdom service manifest tool

Usage:
  swpctl init       Generate a v2 manifest for a project
  swpctl validate   Validate one manifest
  swpctl publish    Publish a validated manifest into services.d
  swpctl package    Package a project using superwisdom.deploy.json
  swpctl deploy     Build, package, and upload a release for approval
  swpctl deployment Query an uploaded deployment job
  swpctl doctor     Inspect a services.d directory
  swpctl version    Print build information

Run "swpctl <command> -h" for command-specific flags.`)
}

func commandInit(args []string) error {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	id := flags.String("id", "", "stable lowercase service id (required)")
	name := flags.String("name", "", "display name; defaults to id")
	description := flags.String("description", "", "short service description")
	server := flags.String("server", "", "SuperWisdom base URL, for example https://panel.example.com; used to derive the default homepage and $schema")
	homepage := flags.String("homepage", "", "service URL; defaults to https://<id>.<server host>")
	icon := flags.String("icon", "", "optional icon URL")
	healthURL := flags.String("health", "", "optional health endpoint URL")
	serviceName := flags.String("service", "", "optional SuperWisdom.* Windows service name for L3 control")
	linuxUnit := flags.String("linux-unit", "", "optional superwisdom-*.service systemd unit for L3 control")
	actionsRaw := flags.String("actions", "start,stop,restart", "comma-separated actions for service control")
	port := flags.Int("port", 0, "optional application port")
	startTimeout := flags.Int("start-timeout", 0, "optional service start timeout in seconds")
	out := flags.String("out", "", "output path; defaults to <id>.json")
	force := flags.Bool("force", false, "overwrite an existing file")
	var tags stringList
	flags.Var(&tags, "tag", "tag to add; may be repeated")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 {
		return errors.New("init does not accept positional arguments")
	}

	*id = strings.TrimSpace(*id)
	if *id == "" {
		return errors.New("-id is required")
	}
	if strings.TrimSpace(*name) == "" {
		*name = *id
	}
	serverBase := strings.TrimSuffix(strings.TrimSpace(*server), "/")
	schemaURL := ""
	serverHost := ""
	if serverBase != "" {
		parsed, err := url.Parse(serverBase)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return errors.New("-server must be an absolute http(s) URL")
		}
		serverBase = parsed.Scheme + "://" + parsed.Host
		serverHost = parsed.Host
		schemaURL = serverBase + "/contract/v2/schema.json"
	}
	if strings.TrimSpace(*homepage) == "" && serverHost != "" {
		*homepage = "https://" + *id + "." + serverHost
	}
	if strings.TrimSpace(*homepage) == "" {
		return errors.New("provide -server or -homepage")
	}
	if strings.TrimSpace(*out) == "" {
		*out = *id + ".json"
	}

	item := manifest.Manifest{
		Schema:        schemaURL,
		SchemaVersion: manifest.SchemaVersion,
		ID:            *id,
		Name:          strings.TrimSpace(*name),
		Description:   strings.TrimSpace(*description),
		Homepage:      strings.TrimSpace(*homepage),
		Icon:          strings.TrimSpace(*icon),
		Tags:          tags,
		Version:       "1.0.0",
		Health:        strings.TrimSpace(*healthURL),
		Control:       manifest.Control{Type: "none"},
		Runtime: manifest.Runtime{
			Port:                *port,
			StartTimeoutSeconds: *startTimeout,
		},
	}
	if strings.TrimSpace(*serviceName) != "" || strings.TrimSpace(*linuxUnit) != "" {
		actions, err := parseActions(*actionsRaw)
		if err != nil {
			return err
		}
		item.Control = manifest.Control{
			Type:    "service",
			Actions: actions,
		}
		if strings.TrimSpace(*serviceName) != "" {
			item.Control.Windows = &manifest.ControlRef{Service: strings.TrimSpace(*serviceName)}
		}
		if strings.TrimSpace(*linuxUnit) != "" {
			item.Control.Linux = &manifest.ControlRef{Unit: strings.TrimSpace(*linuxUnit)}
		}
	}
	item.Normalize()
	if err := item.Validate(); err != nil {
		return err
	}
	if err := item.ValidateHealthTarget(false); err != nil {
		return fmt.Errorf("health target: %w", err)
	}

	data, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	data = append(data, '\n')
	if err := writeNewFile(*out, data, *force); err != nil {
		return err
	}
	fmt.Printf("Created %s\n  id:      %s\n  name:    %s\n  homepage: %s\n", *out, item.ID, item.Name, item.Homepage)
	return nil
}

func commandValidate(args []string) error {
	flags := flag.NewFlagSet("validate", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	file := flags.String("file", "", "manifest file (required)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *file == "" && len(flags.Args()) == 1 {
		*file = flags.Args()[0]
	} else if len(flags.Args()) != 0 {
		return errors.New("validate accepts one -file flag or one positional file")
	}
	if *file == "" {
		return errors.New("-file is required")
	}
	item, err := readManifest(*file)
	if err != nil {
		return err
	}
	fmt.Printf("OK  %s  %s  (%s)\n", item.ID, item.Name, *file)
	return nil
}

func commandPublish(args []string) error {
	flags := flag.NewFlagSet("publish", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	file := flags.String("file", "", "validated manifest file (required)")
	dir := flags.String("dir", defaultServicesDir(), "SuperWisdom services.d directory")
	force := flags.Bool("force", false, "replace an existing manifest after preserving a temporary backup")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 {
		return errors.New("publish does not accept positional arguments")
	}
	if *file == "" {
		return errors.New("-file is required")
	}
	item, err := readManifest(*file)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o750); err != nil {
		return fmt.Errorf("create services directory: %w", err)
	}
	data, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	data = append(data, '\n')
	destination := filepath.Join(*dir, item.ID+".json")
	if err := replaceFile(destination, data, *force); err != nil {
		return err
	}
	fmt.Printf("Published %s -> %s\n", item.ID, destination)
	return nil
}

func commandDoctor(args []string) error {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	dir := flags.String("dir", defaultServicesDir(), "SuperWisdom services.d directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 {
		return errors.New("doctor does not accept positional arguments")
	}
	snapshot := registry.LoadDir(*dir)
	for _, service := range snapshot.Services {
		level := "L1"
		if service.Manifest.Health != "" {
			level = "L2"
		}
		if service.Manifest.Control.IsService() {
			level = "L3"
		}
		fmt.Printf("OK   %-4s %-24s %-38s %s\n", level, service.Manifest.ID, targetOrDash(service.Manifest.Control.Service), service.File)
	}
	for _, issue := range snapshot.Errors {
		if issue.File == "" {
			fmt.Printf("ERR  %s\n", issue.Message)
		} else {
			fmt.Printf("ERR  %-48s %s\n", issue.File, issue.Message)
		}
	}
	if len(snapshot.Errors) > 0 {
		return fmt.Errorf("%d manifest issue(s) found", len(snapshot.Errors))
	}
	fmt.Printf("\n%d service(s) loaded from %s\n", len(snapshot.Services), *dir)
	return nil
}

func readManifest(path string) (manifest.Manifest, error) {
	info, err := os.Stat(path)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("stat manifest: %w", err)
	}
	if info.IsDir() {
		return manifest.Manifest{}, errors.New("manifest path is a directory")
	}
	if info.Size() > maxManifestSize {
		return manifest.Manifest{}, errors.New("manifest exceeds 1 MiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("read manifest: %w", err)
	}
	item, err := manifest.Parse(data)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("%s: %w", path, err)
	}
	return item, nil
}

func writeNewFile(path string, data []byte, force bool) error {
	if !force {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s already exists; use -force to replace it", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect %s: %w", path, err)
		}
	}
	return replaceFile(path, data, force)
}

func replaceFile(destination string, data []byte, force bool) error {
	if !force {
		if _, err := os.Stat(destination); err == nil {
			return fmt.Errorf("%s already exists; use -force to replace it", destination)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect %s: %w", destination, err)
		}
	}
	dir := filepath.Dir(destination)
	temp, err := os.CreateTemp(dir, "."+filepath.Base(destination)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary manifest: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return fmt.Errorf("set temporary manifest permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("write temporary manifest: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("sync temporary manifest: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary manifest: %w", err)
	}

	if !force {
		if err := os.Rename(tempName, destination); err != nil {
			return fmt.Errorf("publish manifest: %w", err)
		}
		return nil
	}

	backup := ""
	if _, err := os.Stat(destination); err == nil {
		backup = fmt.Sprintf("%s.bak-%d", destination, time.Now().UnixNano())
		if err := os.Rename(destination, backup); err != nil {
			return fmt.Errorf("preserve existing manifest: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect existing manifest: %w", err)
	}
	if err := os.Rename(tempName, destination); err != nil {
		if backup != "" {
			_ = os.Rename(backup, destination)
		}
		return fmt.Errorf("replace manifest: %w", err)
	}
	if backup != "" {
		if err := os.Remove(backup); err != nil {
			return fmt.Errorf("manifest published, but backup cleanup failed: %w", err)
		}
	}
	return nil
}

func parseActions(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	actions := make([]string, 0, len(parts))
	for _, part := range parts {
		value := strings.ToLower(strings.TrimSpace(part))
		if value == "" {
			continue
		}
		actions = append(actions, value)
	}
	if len(actions) == 0 {
		return nil, errors.New("-actions must contain at least one action")
	}
	return actions, nil
}

func targetOrDash(target string) string {
	if strings.TrimSpace(target) == "" {
		return "—"
	}
	return target
}

func defaultServicesDir() string {
	if value := strings.TrimSpace(os.Getenv("SWP_SERVICES_DIR")); value != "" {
		return value
	}
	if programData := strings.TrimSpace(os.Getenv("ProgramData")); programData != "" {
		return filepath.Join(programData, "SuperWisdom", "services.d")
	}
	return filepath.Join(".", "data", "services.d")
}

type stringList []string

func (s *stringList) String() string {
	return strings.Join(*s, ",")
}

func (s *stringList) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("tag cannot be empty")
	}
	*s = append(*s, value)
	return nil
}
