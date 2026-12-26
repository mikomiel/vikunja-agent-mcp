package config_test

import (
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/config"
)

func TestRoots(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	path := filepath.Join(t.TempDir(), "ca.pem")
	load := func(content string) (*x509.CertPool, error) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return config.LoadRoots(from(map[string]string{"VIKUNJA_CA_FILE": path}))
	}

	want, err := x509.SystemCertPool()
	if err != nil {
		want = x509.NewCertPool()
	}
	want.AddCert(server.Certificate())
	for _, content := range []string{certificate, "\ufeff" + certificate} {
		if got, err := load(content); err != nil || !got.Equal(want) {
			t.Errorf("%.10q: got %v, want the authorities of the host and the one of the file", content, err)
		}
	}
	if got, err := config.LoadRoots(from(nil)); err != nil || got != nil {
		t.Errorf("without the variable: got %v and %v", got, err)
	}

	for content, contains := range map[string]string{
		"": "no certificate", "no PEM": "no certificate", certificate + strings.Repeat("\n", 1<<20): "larger than",
	} {
		if _, err := load(content); err == nil || !strings.Contains(err.Error(), "VIKUNJA_CA_FILE: the file ") ||
			!strings.Contains(err.Error(), contains) {
			t.Errorf("a file of %d bytes: got %v, want %q", len(content), err, contains)
		}
	}
	for value, contains := range map[string]string{" ": "is set but blank", path + ".missing": "VIKUNJA_CA_FILE: open "} {
		_, err := config.LoadRoots(from(map[string]string{"VIKUNJA_CA_FILE": value}))
		if err == nil || !strings.Contains(err.Error(), contains) {
			t.Errorf("%q: got %v, want %q", value, err, contains)
		}
	}
}
