package ingress

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type commandRecorder struct {
	mu         sync.Mutex
	calls      [][]string
	failTest   int
	failReload int
}

func (r *commandRecorder) run(_ context.Context, _ string, _ string, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string(nil), args...))
	for _, argument := range args {
		switch argument {
		case "-t":
			if r.failTest > 0 {
				r.failTest--
				return []byte("nginx: [emerg] invalid"), errors.New("exit status 1")
			}
		case "reload":
			if r.failReload > 0 {
				r.failReload--
				return []byte("nginx: reload failed"), errors.New("exit status 1")
			}
		}
	}
	return []byte("ok"), nil
}

func (r *commandRecorder) count(suffix string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, call := range r.calls {
		if len(call) > 0 && call[len(call)-1] == suffix {
			total++
		}
	}
	return total
}

type ingressFixture struct {
	manager    *Manager
	recorder   *commandRecorder
	sitesDir   string
	mainConfig string
	root       string
}

func newIngressFixture(t *testing.T, certificateHost string) *ingressFixture {
	t.Helper()
	root := t.TempDir()
	sitesDir := filepath.Join(root, "conf", "superwisdom.d")
	if err := os.MkdirAll(sitesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "nginx.exe")
	if err := os.WriteFile(exe, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	mainConfig := filepath.Join(root, "conf", "nginx.conf")
	main := "worker_processes 1;\nhttp {\n    include " +
		filepath.ToSlash(filepath.Join(sitesDir, "*.conf")) + ";\n}\n"
	if err := os.WriteFile(mainConfig, []byte(main), 0o600); err != nil {
		t.Fatal(err)
	}
	certificate, privateKey := writeTestCertificate(t, root, certificateHost)
	manager, err := New(Options{
		Executable:  exe,
		MainConfig:  mainConfig,
		SitesDir:    sitesDir,
		Certificate: certificate,
		PrivateKey:  privateKey,
		Domain:      "panel.example.com",
		Timeout:     time.Second,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	recorder := &commandRecorder{}
	manager.runCommand = recorder.run
	return &ingressFixture{
		manager:    manager,
		recorder:   recorder,
		sitesDir:   sitesDir,
		mainConfig: mainConfig,
		root:       root,
	}
}

func sampleSite() Site {
	return Site{
		ServiceID: "sample-bot",
		Host:      "sample-bot.panel.example.com",
		Upstream:  "127.0.0.1:8090",
	}
}

func TestApplyWritesSiteAndReloads(t *testing.T) {
	f := newIngressFixture(t, "*.panel.example.com")
	change, err := f.manager.Apply(context.Background(), sampleSite())
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if !change.Changed || change.Path == "" {
		t.Fatalf("change = %#v", change)
	}
	data, err := os.ReadFile(filepath.Join(f.sitesDir, "sample-bot.conf"))
	if err != nil {
		t.Fatalf("read site: %v", err)
	}
	text := string(data)
	for _, want := range []string{
		"# Managed by SuperWisdom panel; service id: sample-bot.",
		"server_name sample-bot.panel.example.com;",
		"proxy_pass http://127.0.0.1:8090;",
		"proxy_set_header Connection $connection_upgrade;",
		"return 308 https://$host$request_uri;",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("site missing %q:\n%s", want, text)
		}
	}
	if f.recorder.count("-t") != 1 || f.recorder.count("reload") != 1 {
		t.Fatalf("commands = %#v", f.recorder.calls)
	}

	again, err := f.manager.Apply(context.Background(), sampleSite())
	if err != nil {
		t.Fatalf("second Apply() error = %v", err)
	}
	if again.Changed {
		t.Fatal("identical site reported a change")
	}
	if f.recorder.count("reload") != 1 {
		t.Fatalf("identical site triggered another reload: %#v", f.recorder.calls)
	}

	if err := f.manager.Restore(context.Background(), change); err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.sitesDir, "sample-bot.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("site still exists after restore: %v", err)
	}
	if f.recorder.count("reload") != 2 {
		t.Fatalf("restore did not reload: %#v", f.recorder.calls)
	}
}

func TestApplyRejectsHostConflict(t *testing.T) {
	f := newIngressFixture(t, "*.panel.example.com")
	existing := filepath.Join(f.root, "conf", "superwisdom.conf")
	if err := os.WriteFile(existing, []byte("server_name sample-bot.panel.example.com;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := f.manager.Apply(context.Background(), sampleSite())
	if err == nil || !strings.Contains(err.Error(), "already declared") {
		t.Fatalf("Apply() error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.sitesDir, "sample-bot.conf")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("site file written despite conflict: %v", statErr)
	}
}

func TestApplyRefusesForeignSiteFile(t *testing.T) {
	f := newIngressFixture(t, "*.panel.example.com")
	path := filepath.Join(f.sitesDir, "sample-bot.conf")
	if err := os.WriteFile(path, []byte("server { listen 80; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Apply(context.Background(), sampleSite()); err == nil ||
		!strings.Contains(err.Error(), "not managed by SuperWisdom") {
		t.Fatalf("Apply() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "server { listen 80; }\n" {
		t.Fatalf("foreign file changed: %q err=%v", data, err)
	}
}

func TestRemoveRefusesForeignSiteFile(t *testing.T) {
	f := newIngressFixture(t, "*.panel.example.com")
	path := filepath.Join(f.sitesDir, "sample-bot.conf")
	if err := os.WriteFile(path, []byte("server { listen 80; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Remove(context.Background(), "sample-bot"); err == nil {
		t.Fatal("Remove() removed a file SuperWisdom does not own")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("foreign file missing: %v", err)
	}
	if _, err := f.manager.Remove(context.Background(), "superwisdom-missing"); err != nil {
		t.Fatalf("Remove(missing) error = %v", err)
	}
}

func TestNewRequiresInclude(t *testing.T) {
	root := t.TempDir()
	sitesDir := filepath.Join(root, "conf", "superwisdom.d")
	if err := os.MkdirAll(sitesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "nginx.exe")
	if err := os.WriteFile(exe, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	mainConfig := filepath.Join(root, "conf", "nginx.conf")
	if err := os.WriteFile(mainConfig, []byte("http {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	certificate, privateKey := writeTestCertificate(t, root, "*.panel.example.com")
	_, err := New(Options{
		Executable:  exe,
		MainConfig:  mainConfig,
		SitesDir:    sitesDir,
		Certificate: certificate,
		PrivateKey:  privateKey,
		Domain:      "panel.example.com",
	})
	if err == nil || !strings.Contains(err.Error(), "does not include") {
		t.Fatalf("New() error = %v", err)
	}
}

func TestApplyRejectsCertificateThatDoesNotCoverHost(t *testing.T) {
	f := newIngressFixture(t, "*.other.home.arpa")
	if _, err := f.manager.Apply(context.Background(), sampleSite()); err == nil ||
		!strings.Contains(err.Error(), "does not cover") {
		t.Fatalf("Apply() error = %v", err)
	}
}

func TestApplyRestoresWhenValidationCommandFails(t *testing.T) {
	f := newIngressFixture(t, "*.panel.example.com")
	f.recorder.failTest = 1
	if _, err := f.manager.Apply(context.Background(), sampleSite()); err == nil ||
		!strings.Contains(err.Error(), "nginx -t failed") {
		t.Fatalf("Apply() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.sitesDir, "sample-bot.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed site was left on disk: %v", err)
	}
}

func TestApplyRestoresWhenReloadFails(t *testing.T) {
	f := newIngressFixture(t, "*.panel.example.com")
	f.recorder.failReload = 1
	if _, err := f.manager.Apply(context.Background(), sampleSite()); err == nil ||
		!strings.Contains(err.Error(), "nginx reload failed") {
		t.Fatalf("Apply() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.sitesDir, "sample-bot.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed site was left on disk: %v", err)
	}
}

func writeTestCertificate(t *testing.T, dir, host string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		DNSNames:              []string{host},
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate := filepath.Join(dir, "cert.pem")
	privateKey := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certificate, pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: der,
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(privateKey, []byte("test-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	return certificate, privateKey
}
