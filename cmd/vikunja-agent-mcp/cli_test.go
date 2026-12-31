package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	json "encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type failWriter struct{ err error }

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func writeTestCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "synthetic-test-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return write(t, "ca.pem", string(pemBytes))
}

func TestRootHelpListsSubcommands(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		t.Run(flag, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if err := run(t.Context(), []string{flag}, from(nil), &stdout, &stderr); err != nil {
				t.Fatalf("run(%s) returned error: %v", flag, err)
			}
			if stdout.Len() != 0 {
				t.Errorf("help wrote %q to stdout", stdout.String())
			}
			help := stderr.String()
			for _, want := range []string{
				"check-config",
				"check-update",
				"close",
				"doctor",
				"ready",
				"-version",
				"environment variables",
				"https://github.com/mikomiel/vikunja-agent-mcp/blob/main/docs/configuration.md",
			} {
				if !strings.Contains(help, want) {
					t.Errorf("help missing %q: %s", want, help)
				}
			}
		})
	}
}

func TestVersionRejectsExtraArguments(t *testing.T) {
	var stdout, stderr strings.Builder
	err := run(t.Context(), []string{"--version", "check-config"}, from(nil), &stdout, &stderr)
	if err == nil || stdout.Len() != 0 {
		t.Fatalf("got err=%v stdout=%q, want error and empty stdout", err, stdout.String())
	}
}

func TestSubcommandDispatchExitCode(t *testing.T) {
	var stdout, stderr strings.Builder
	err := run(t.Context(), []string{"check-config", "--unknown"}, from(nil), &stdout, &stderr)
	coded, ok := errors.AsType[exitError](err)
	if !ok || coded.code != 2 {
		t.Fatalf("got err=%v, want exitError{code: 2}", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("unexpected stdout: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "check-config:") {
		t.Errorf("stderr missing prefix: %q", stderr.String())
	}
}

func TestCheckConfigSubprocessExitCodes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	t.Run("valid", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, os.Args[0], "check-config")
		cmd.WaitDelay = 5 * time.Second
		cmd.Env = []string{"SERVE_FOR_A_TEST=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("exit err=%v output=%q", err, string(out))
		}
		if !strings.Contains(string(out), "config ok") {
			t.Errorf("unexpected output: %q", string(out))
		}
	})

	t.Run("invalid", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, os.Args[0], "check-config", "--bogus")
		cmd.WaitDelay = 5 * time.Second
		cmd.Env = []string{"SERVE_FOR_A_TEST=1"}
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exitErr.ExitCode() != 2 {
			t.Fatalf("got err=%v (stderr=%q), want exit code 2", err, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("unexpected stdout: %q", stdout.String())
		}
		if strings.Count(stderr.String(), name+":") != 0 {
			t.Errorf("stderr should not duplicate binary prefix: %q", stderr.String())
		}
	})
}

func TestCheckConfigHelpAndBadArgs(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		t.Run("help_"+flag, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := runCheckConfig([]string{flag}, from(nil), &stdout, &stderr); code != 0 {
				t.Fatalf("got code %d, stderr=%q", code, stderr.String())
			}
			if !strings.Contains(stdout.String(), "Usage: vikunja-agent-mcp check-config") {
				t.Errorf("unexpected help: %q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("unexpected stderr: %q", stderr.String())
			}
		})
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown_flag", args: []string{"--nope"}, want: "flag provided but not defined"},
		{name: "positional_arg", args: []string{"extra"}, want: `unexpected argument "extra"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := runCheckConfig(tc.args, from(nil), &stdout, &stderr); code != 2 {
				t.Fatalf("got code %d, want 2 (stderr=%q)", code, stderr.String())
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stdout=%q stderr=%q, want %q", stdout.String(), stderr.String(), tc.want)
			}
		})
	}

	t.Run("stdout_write_error", func(t *testing.T) {
		var stderr strings.Builder
		code := runCheckConfig(nil, from(nil), failWriter{errors.New("disk full")}, &stderr)
		if code != 1 {
			t.Fatalf("got code %d, want 1", code)
		}
	})
}

func TestCheckConfigValidAndNoNetworkCalls(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(upstream.Close)

	tokenPath := write(t, "token", "synthetic-secret-token-value\n")
	caPath := writeTestCA(t)
	boardPath := write(t, "board.toml", fmt.Sprintf("project = \"Demo\"\n[actors.alex]\ntoken_file = '%s'\n", tokenPath))

	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "minimal_env",
			env:  map[string]string{"VIKUNJA_URL": upstream.URL, "VIKUNJA_TOKEN": "synthetic-secret-token-value"},
			want: "config ok (transport=stdio)\n",
		},
		{
			name: "board_token_ca_http",
			env: map[string]string{
				"VIKUNJA_URL":           upstream.URL,
				"VIKUNJA_CA_FILE":       caPath,
				"VIKUNJA_MCP_CONFIG":    boardPath,
				"VIKUNJA_MCP_TRANSPORT": "http",
				"VIKUNJA_MCP_HOST":      "127.0.0.1",
			},
			want: "config ok (transport=http)\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := runCheckConfig(nil, from(tc.env), &stdout, &stderr); code != 0 {
				t.Fatalf("got code %d, stderr=%q", code, stderr.String())
			}
			if stdout.String() != tc.want {
				t.Errorf("stdout=%q, want %q", stdout.String(), tc.want)
			}
			if stderr.Len() != 0 {
				t.Errorf("unexpected stderr: %q", stderr.String())
			}
			if strings.Contains(stdout.String(), "synthetic-secret-token-value") {
				t.Errorf("secret leaked to stdout")
			}
		})
	}

	if got := hits.Load(); got != 0 {
		t.Errorf("check-config made %d network requests, want 0", got)
	}

	t.Run("does_not_bind_http_port", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		_, port, err := net.SplitHostPort(ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr strings.Builder
		code := runCheckConfig(nil, from(map[string]string{
			"VIKUNJA_MCP_TRANSPORT": "http",
			"VIKUNJA_MCP_HOST":      "127.0.0.1",
			"VIKUNJA_MCP_PORT":      port,
			"VIKUNJA_TOKEN":         "synthetic-token",
		}), &stdout, &stderr)
		if code != 0 || stdout.String() != "config ok (transport=http)\n" || stderr.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})
}

func TestCheckConfigPinnedActorTokenFiles(t *testing.T) {
	validToken := write(t, "valid-token", "synthetic-pinned-secret\n")
	missingToken := filepath.Join(t.TempDir(), "missing-token")
	cfg := write(t, "pinned-actors.toml", fmt.Sprintf(
		"[actors.alex]\ntoken_file = '%s'\n[actors.sam]\ntoken_file = '%s'\n", validToken, missingToken))

	t.Run("skips_non_pinned_missing_file", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runCheckConfig(nil, from(map[string]string{
			"VIKUNJA_MCP_CONFIG":       cfg,
			"VIKUNJA_MCP_PINNED_ACTOR": "alex",
		}), &stdout, &stderr)
		if code != 0 || stdout.String() != "config ok (transport=stdio)\n" || stderr.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("fails_on_pinned_missing_file", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runCheckConfig(nil, from(map[string]string{
			"VIKUNJA_MCP_CONFIG":       cfg,
			"VIKUNJA_MCP_PINNED_ACTOR": "sam",
		}), &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "actors.sam.token_file") {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})
}

func TestCheckConfigInvalidAndSecretRedaction(t *testing.T) {
	const (
		secretToken = "tk_synthetic_super_secret_123456"
		secretURL   = "https://alice:secret-password-999@vikunja.example.com"
	)
	missingToken := filepath.Join(t.TempDir(), "missing-token")
	emptyToken := write(t, "empty-token", "  \n")
	oversizedToken := write(t, "oversized-token", secretToken+strings.Repeat("x", 5000))
	validToken := write(t, "valid-token", secretToken+"\n")
	dirAsToken := t.TempDir()
	badCA := write(t, "bad-ca.pem", "not a certificate")
	badTOML := write(t, "bad.toml", "unknown_key = true\n")
	actorMissingFile := write(t, "actors-missing.toml", fmt.Sprintf(
		"[actors.alex]\ntoken_file = '%s'\n[actors.sam]\ntoken_file = '%s'\n", validToken, missingToken))
	actorTokenInEnvName := write(t, "actors-secret.toml", fmt.Sprintf(
		"[actors.alex]\ntoken_env = %q\n", secretToken))

	cases := []struct {
		name     string
		env      map[string]string
		wantText string
	}{
		{
			name:     "bad_url_with_credentials",
			env:      map[string]string{"VIKUNJA_URL": secretURL},
			wantText: "VIKUNJA_URL",
		},
		{
			name:     "unknown_toml_key",
			env:      map[string]string{"VIKUNJA_MCP_CONFIG": badTOML},
			wantText: "unknown key",
		},
		{
			name:     "invalid_ca_pem",
			env:      map[string]string{"VIKUNJA_CA_FILE": badCA},
			wantText: "VIKUNJA_CA_FILE",
		},
		{
			name:     "missing_token_file",
			env:      map[string]string{"VIKUNJA_TOKEN_FILE": missingToken},
			wantText: "VIKUNJA_TOKEN_FILE",
		},
		{
			name:     "empty_token_file",
			env:      map[string]string{"VIKUNJA_TOKEN_FILE": emptyToken},
			wantText: "the file is empty",
		},
		{
			name:     "directory_token_file",
			env:      map[string]string{"VIKUNJA_TOKEN_FILE": dirAsToken},
			wantText: "VIKUNJA_TOKEN_FILE",
		},
		{
			name:     "oversized_token_file",
			env:      map[string]string{"VIKUNJA_TOKEN_FILE": oversizedToken},
			wantText: "larger than",
		},
		{
			name:     "unusable_actor_token_file",
			env:      map[string]string{"VIKUNJA_MCP_CONFIG": actorMissingFile},
			wantText: "actors.sam.token_file",
		},
		{
			name:     "token_in_token_env_name",
			env:      map[string]string{"VIKUNJA_MCP_CONFIG": actorTokenInEnvName},
			wantText: "actors.alex.token_env",
		},
		{
			name:     "pasted_secret_as_token_file_path",
			env:      map[string]string{"VIKUNJA_TOKEN_FILE": secretToken},
			wantText: "VIKUNJA_TOKEN_FILE",
		},
		{
			name:     "missing_auth_token_file",
			env:      map[string]string{"VIKUNJA_MCP_AUTH_TOKEN_FILE": missingToken},
			wantText: "VIKUNJA_MCP_AUTH_TOKEN_FILE",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runCheckConfig(nil, from(tc.env), &stdout, &stderr)
			if code != 2 {
				t.Fatalf("got code %d, want 2 (stderr=%q)", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("unexpected stdout: %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantText) {
				t.Errorf("stderr=%q, want substring %q", stderr.String(), tc.wantText)
			}
			for _, secret := range []string{secretToken, "secret-password-999"} {
				if strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
					t.Errorf("secret %q leaked: stdout=%q stderr=%q", secret, stdout.String(), stderr.String())
				}
			}
		})
	}
}

func TestDefaultCheckUpdateClientHardening(t *testing.T) {
	client := defaultCheckUpdateClient()
	if client.Timeout != 10*time.Second {
		t.Errorf("Timeout=%v, want 10s", client.Timeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport.TLSClientConfig == nil || transport.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Errorf("TLSClientConfig.MinVersion must be >= TLS 1.2")
	}
	if client.CheckRedirect == nil {
		t.Fatal("CheckRedirect must be set")
	}
	if err := client.CheckRedirect(nil, nil); !errors.Is(err, errRedirectRefused) {
		t.Errorf("CheckRedirect returned %v, want errRedirectRefused", err)
	}
}

func TestValidateCheckUpdateURL(t *testing.T) {
	for _, bad := range []string{
		"http://api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest",
		"https://user:pass@api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest",
		"https://api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest?a=1",
		"https://api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest?",
		"https://api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest#frag",
		"https://api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest#",
		"https:///releases/latest",
	} {
		t.Run(bad, func(t *testing.T) {
			if _, err := validateCheckUpdateURL(bad); err == nil {
				t.Errorf("expected error for %q", bad)
			}
		})
	}
	got, err := validateCheckUpdateURL("")
	if err != nil || got != defaultCheckUpdateURL {
		t.Errorf("empty URL gave (%q, %v), want (%q, nil)", got, err, defaultCheckUpdateURL)
	}
}

func TestCheckUpdateHelpAndBadArgs(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		t.Run("help_"+flag, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runCheckUpdate(t.Context(), checkUpdateOptions{
				Args:   []string{flag},
				Stdout: &stdout,
				Stderr: &stderr,
			})
			if code != 0 || !strings.Contains(stdout.String(), "check-update [--json]") || stderr.Len() != 0 {
				t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}

	for _, args := range [][]string{{"--unknown"}, {"extra"}} {
		t.Run(args[0], func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runCheckUpdate(t.Context(), checkUpdateOptions{
				Args:   args,
				Stdout: &stdout,
				Stderr: &stderr,
			})
			if code != 2 || stdout.Len() != 0 || stderr.Len() == 0 {
				t.Errorf("args=%v gave code=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestCheckUpdateResponses(t *testing.T) {
	noFiles := func(string) bool { return false }

	t.Run("update_available_json_and_headers", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
				t.Errorf("Accept=%q", got)
			}
			if got := r.Header.Get("User-Agent"); got != "vikunja-agent-mcp/0.4.0" {
				t.Errorf("User-Agent=%q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3","body":"extra field ignored"}`)
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runCheckUpdate(t.Context(), checkUpdateOptions{
			Args:           []string{"--json"},
			CurrentVersion: "\r\nv0.4.0\r\n",
			EndpointURL:    srv.URL + "/releases/latest",
			HTTPClient:     srv.Client(),
			ExecutablePath: "/var/lib/alex/.local/share/uv/tools/vikunja-agent-mcp/bin/vikunja-agent-mcp",
			FileExists:     noFiles,
			Stdout:         &stdout,
			Stderr:         &stderr,
		})
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		raw := stdout.String()
		if strings.Count(raw, "\n") != 1 || !strings.HasSuffix(raw, "\n") {
			t.Fatalf("expected single line JSON, got %q", raw)
		}
		want := `{"current_version":"0.4.0","latest_version":"1.2.3","status":"update_available","update_available":true,"release_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3","install_method":"uv_tool","update_command":"uv tool upgrade vikunja-agent-mcp"}` + "\n"
		if raw != want {
			t.Errorf("got JSON:\n%s\nwant:\n%s", raw, want)
		}
	})

	t.Run("update_available_text", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":""}`)
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runCheckUpdate(t.Context(), checkUpdateOptions{
			CurrentVersion: "0.4.0",
			EndpointURL:    srv.URL,
			HTTPClient:     srv.Client(),
			ExecutablePath: "/usr/local/bin/vikunja-agent-mcp",
			FileExists:     noFiles,
			Stdout:         &stdout,
			Stderr:         &stderr,
		})
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		for _, want := range []string{
			"update available: 0.4.0 -> 1.2.3",
			"install method: standalone",
			"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3",
			"@v1.2.3",
		} {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("stdout=%q missing %q", stdout.String(), want)
			}
		}
	})

	for _, tc := range []struct {
		name      string
		current   string
		latestTag string
		status    string
		avail     bool
	}{
		{name: "up_to_date_equal", current: "1.2.3", latestTag: "v1.2.3", status: "up_to_date", avail: false},
		{name: "up_to_date_newer", current: "2.0.0", latestTag: "v1.2.3", status: "up_to_date", avail: false},
		{name: "dev_empty", current: "", latestTag: "v1.2.3", status: "dev_build", avail: false},
		{name: "dev_literal", current: "dev", latestTag: "v1.2.3", status: "dev_build", avail: false},
		{name: "dev_pseudo_version", current: "0.0.0-20261228120000-abcdef012345", latestTag: "v1.2.3", status: "dev_build", avail: false},
		{name: "dev_dirty", current: "1.2.3+dirty", latestTag: "v1.2.3", status: "dev_build", avail: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"tag_name":%q,"html_url":""}`, tc.latestTag)
			}))
			t.Cleanup(srv.Close)

			var stdout, stderr strings.Builder
			code := runCheckUpdate(t.Context(), checkUpdateOptions{
				Args:           []string{"--json"},
				CurrentVersion: tc.current,
				EndpointURL:    srv.URL,
				HTTPClient:     srv.Client(),
				ExecutablePath: "/usr/local/bin/vikunja-agent-mcp",
				FileExists:     noFiles,
				Stdout:         &stdout,
				Stderr:         &stderr,
			})
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("code=%d stderr=%q", code, stderr.String())
			}
			var got checkUpdateResult
			if err := json.Unmarshal([]byte(stdout.String()), &got); err != nil {
				t.Fatalf("unmarshal %q: %v", stdout.String(), err)
			}
			if got.Status != tc.status || got.UpdateAvailable != tc.avail {
				t.Errorf("got status=%q avail=%v, want %q %v", got.Status, got.UpdateAvailable, tc.status, tc.avail)
			}
			if got.ReleaseURL != canonicalReleaseTagPrefix+tc.latestTag {
				t.Errorf("got release_url=%q, want fallback %q", got.ReleaseURL, canonicalReleaseTagPrefix+tc.latestTag)
			}
		})
	}

	t.Run("exact_1mib_body_succeeds", func(t *testing.T) {
		payload := `{"tag_name":"v1.0.0","html_url":""}`
		padded := payload + strings.Repeat(" ", maxCheckUpdateBytes-len(payload))
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, padded)
		}))
		t.Cleanup(srv.Close)

		var stdout, stderr strings.Builder
		code := runCheckUpdate(t.Context(), checkUpdateOptions{
			Args:           []string{"--json"},
			CurrentVersion: "0.9.0",
			EndpointURL:    srv.URL,
			HTTPClient:     srv.Client(),
			ExecutablePath: "/usr/local/bin/vikunja-agent-mcp",
			FileExists:     noFiles,
			Stdout:         &stdout,
			Stderr:         &stderr,
		})
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
	})

	for _, tc := range []struct {
		name    string
		current string
		wants   []string
	}{
		{
			name:    "up_to_date_text",
			current: "1.2.3",
			wants:   []string{"up to date: 1.2.3 (latest 1.2.3)", "install method: standalone"},
		},
		{
			name:    "dev_build_text",
			current: "dev",
			wants:   []string{"dev build: dev (latest release 1.2.3)", "install method: standalone", canonicalReleaseTagPrefix + "v1.2.3"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":""}`)
			}))
			t.Cleanup(srv.Close)

			var stdout, stderr strings.Builder
			code := runCheckUpdate(t.Context(), checkUpdateOptions{
				CurrentVersion: tc.current,
				EndpointURL:    srv.URL,
				HTTPClient:     srv.Client(),
				ExecutablePath: "/usr/local/bin/vikunja-agent-mcp",
				FileExists:     noFiles,
				Stdout:         &stdout,
				Stderr:         &stderr,
			})
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("code=%d stderr=%q", code, stderr.String())
			}
			for _, want := range tc.wants {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout=%q missing %q", stdout.String(), want)
				}
			}
		})
	}
}

func TestCheckUpdateFailures(t *testing.T) {
	noFiles := func(string) bool { return false }

	cases := []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{
			name: "redirect_refused",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/other", http.StatusFound)
			},
			wantErr: "redirects are refused",
		},
		{
			name: "oversize_body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				payload := `{"tag_name":"v1.0.0","html_url":""}`
				fmt.Fprint(w, payload+strings.Repeat(" ", maxCheckUpdateBytes+1-len(payload)))
			},
			wantErr: "exceeds 1 MiB limit",
		},
		{
			name: "http_404",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
			wantErr: "unexpected HTTP status 404",
		},
		{
			name: "http_500",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantErr: "unexpected HTTP status 500",
		},
		{
			name: "invalid_json",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{not json`)
			},
			wantErr: "invalid JSON response",
		},
		{
			name: "duplicate_json_key",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.0.0","tag_name":"v2.0.0"}`)
			},
			wantErr: "invalid JSON response",
		},
		{
			name: "tag_missing_v",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"1.2.3"}`)
			},
			wantErr: "invalid release tag format",
		},
		{
			name: "tag_leading_zero",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v01.2.3"}`)
			},
			wantErr: "invalid release tag format",
		},
		{
			name: "tag_prerelease",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3-rc.1"}`)
			},
			wantErr: "invalid release tag format",
		},
		{
			name: "tag_trailing_newline",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, "{\"tag_name\":\"v1.2.3\\n\"}")
			},
			wantErr: "invalid release tag format",
		},
		{
			name: "url_wrong_host",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://evil.example/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3"}`)
			},
			wantErr: "unexpected host or prefix",
		},
		{
			name: "url_http_scheme",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"http://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3"}`)
			},
			wantErr: "unexpected host or prefix",
		},
		{
			name: "url_dotdot",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/../other"}`)
			},
			wantErr: "unexpected host or prefix",
		},
		{
			name: "url_encoded_dotdot",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/%2e%2e/other"}`)
			},
			wantErr: "unexpected host or prefix",
		},
		{
			name: "url_userinfo",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://user@github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3"}`)
			},
			wantErr: "unexpected host or prefix",
		},
		{
			name: "url_fragment",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3#top"}`)
			},
			wantErr: "must not contain a fragment",
		},
		{
			name: "url_trailing_hash",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3#"}`)
			},
			wantErr: "must not contain a fragment",
		},
		{
			name: "url_query",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3?x=1"}`)
			},
			wantErr: "must not contain a query string",
		},
		{
			name: "url_trailing_question",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3?"}`)
			},
			wantErr: "must not contain a query string",
		},
		{
			name: "url_interior_space",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3 extra"}`)
			},
			wantErr: "must not contain whitespace",
		},
		{
			name: "url_control_char",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, "{\"tag_name\":\"v1.2.3\",\"html_url\":\"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v1.2.3\\n\"}")
			},
			wantErr: "control characters",
		},
		{
			name: "url_too_long",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				long := "https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/" + strings.Repeat("a", maxReleaseURLLen)
				fmt.Fprintf(w, `{"tag_name":"v1.2.3","html_url":%q}`, long)
			},
			wantErr: "maximum length",
		},
		{
			name: "url_wrong_tag",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v9.9.9"}`)
			},
			wantErr: "does not match release tag",
		},
		{
			name: "url_releases_index",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"tag_name":"v1.2.3","html_url":"https://github.com/mikomiel/vikunja-agent-mcp/releases/"}`)
			},
			wantErr: "does not match release tag",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(tc.handler)
			t.Cleanup(srv.Close)

			var stdout, stderr strings.Builder
			code := runCheckUpdate(t.Context(), checkUpdateOptions{
				Args:           []string{"--json"},
				CurrentVersion: "0.4.0",
				EndpointURL:    srv.URL,
				HTTPClient:     srv.Client(),
				ExecutablePath: "/usr/local/bin/vikunja-agent-mcp",
				FileExists:     noFiles,
				Stdout:         &stdout,
				Stderr:         &stderr,
			})
			if code != 1 {
				t.Fatalf("code=%d, want 1 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("unexpected stdout: %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("stderr=%q, want %q", stderr.String(), tc.wantErr)
			}
		})
	}

	t.Run("canceled_context", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"tag_name":"v1.2.3"}`)
		}))
		t.Cleanup(srv.Close)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		var stdout, stderr strings.Builder
		code := runCheckUpdate(ctx, checkUpdateOptions{
			CurrentVersion: "0.4.0",
			EndpointURL:    srv.URL,
			HTTPClient:     srv.Client(),
			Stdout:         &stdout,
			Stderr:         &stderr,
		})
		if code != 1 || !strings.Contains(stderr.String(), "request canceled") {
			t.Errorf("code=%d stderr=%q", code, stderr.String())
		}
	})

	t.Run("deadline_exceeded", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := runCheckUpdate(t.Context(), checkUpdateOptions{
			CurrentVersion: "0.4.0",
			EndpointURL:    "https://releases.example.invalid/latest",
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					return nil, context.DeadlineExceeded
				}),
			},
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "request timed out") {
			t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("transport_error_redacts_proxy_secret", func(t *testing.T) {
		const proxySecret = "synthetic-proxy-password-777"
		var stdout, stderr strings.Builder
		code := runCheckUpdate(t.Context(), checkUpdateOptions{
			CurrentVersion: "0.4.0",
			EndpointURL:    "https://releases.example.invalid/latest",
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					return nil, errors.New("proxyconnect tcp: https://alice:" + proxySecret + "@proxy.example.invalid:3128: refused")
				}),
			},
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "request failed") {
			t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		if strings.Contains(stderr.String(), proxySecret) || strings.Contains(stderr.String(), "proxy.example.invalid") {
			t.Errorf("transport error leaked details: %q", stderr.String())
		}
	})

	t.Run("stdout_write_error", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"tag_name":"v1.2.3"}`)
		}))
		t.Cleanup(srv.Close)

		var stderr strings.Builder
		code := runCheckUpdate(t.Context(), checkUpdateOptions{
			Args:           []string{"--json"},
			CurrentVersion: "0.4.0",
			EndpointURL:    srv.URL,
			HTTPClient:     srv.Client(),
			ExecutablePath: "/usr/local/bin/vikunja-agent-mcp",
			FileExists:     noFiles,
			Stdout:         failWriter{errors.New("broken pipe")},
			Stderr:         &stderr,
		})
		if code != 1 {
			t.Errorf("code=%d, want 1", code)
		}
	})
}

func noEnvironment(string) string { return "" }

func TestDetectInstallMethod(t *testing.T) {
	noFiles := func(string) bool { return false }
	has := func(target string) func(string) bool {
		return func(p string) bool { return p == target }
	}

	cases := []struct {
		name       string
		exe        string
		fileExists func(string) bool
		wantMethod string
		wantHint   string
	}{
		{
			name:       "container_dockerenv",
			exe:        "/usr/local/bin/vikunja-agent-mcp",
			fileExists: has("/.dockerenv"),
			wantMethod: "container",
			wantHint:   containerDocsURL,
		},
		{
			name:       "container_podman",
			exe:        "/usr/local/bin/vikunja-agent-mcp",
			fileExists: has("/run/.containerenv"),
			wantMethod: "container",
			wantHint:   containerDocsURL,
		},
		{
			name:       "uv_tool_linux",
			exe:        "/var/lib/alex/.local/share/uv/tools/vikunja-agent-mcp/bin/vikunja-agent-mcp",
			fileExists: has("/.dockerenv"),
			wantMethod: "uv_tool",
			wantHint:   "uv tool upgrade vikunja-agent-mcp",
		},
		{
			name:       "uv_tool_hyphen",
			exe:        "/usr/local/uv-tools/vikunja-agent-mcp/bin/vikunja-agent-mcp",
			fileExists: noFiles,
			wantMethod: "uv_tool",
			wantHint:   "uv tool upgrade vikunja-agent-mcp",
		},
		{
			name:       "uv_tool_data_windows",
			exe:        `C:\Users\alex\AppData\Roaming\uv\data\tools\vikunja-agent-mcp\Scripts\vikunja-agent-mcp.exe`,
			fileExists: noFiles,
			wantMethod: "uv_tool",
			wantHint:   "uv tool upgrade vikunja-agent-mcp",
		},
		{
			name:       "pipx_linux",
			exe:        "/var/lib/alex/.local/pipx/venvs/vikunja-agent-mcp/bin/vikunja-agent-mcp",
			fileExists: noFiles,
			wantMethod: "pipx",
			wantHint:   "pipx upgrade vikunja-agent-mcp",
		},
		{
			name:       "pipx_windows",
			exe:        `C:\Users\alex\pipx\venvs\vikunja-agent-mcp\Scripts\vikunja-agent-mcp.exe`,
			fileExists: noFiles,
			wantMethod: "pipx",
			wantHint:   "pipx upgrade vikunja-agent-mcp",
		},
		{
			name:       "claude_plugin_uv_cache_linux",
			exe:        "/var/lib/alex/.cache/uv/archive-v0/abc123/bin/vikunja-agent-mcp",
			fileExists: noFiles,
			wantMethod: "claude_plugin",
			wantHint:   "claude plugin marketplace update vikunja-agent-mcp && claude plugin update vikunja-agent-mcp@vikunja-agent-mcp",
		},
		{
			name:       "claude_plugin_uv_cache_macos",
			exe:        strings.Join([]string{"", "Users", "alex", "Library", "Caches", "uv", "archive-v0", "abc123", "bin", "vikunja-agent-mcp"}, "/"),
			fileExists: noFiles,
			wantMethod: "claude_plugin",
			wantHint:   "claude plugin marketplace update vikunja-agent-mcp && claude plugin update vikunja-agent-mcp@vikunja-agent-mcp",
		},
		{
			name:       "claude_plugin_uv_cache_windows",
			exe:        `C:\Users\alex\AppData\Local\uv\cache\archive-v0\abc123\Scripts\vikunja-agent-mcp.exe`,
			fileExists: noFiles,
			wantMethod: "claude_plugin",
			wantHint:   "claude plugin marketplace update vikunja-agent-mcp && claude plugin update vikunja-agent-mcp@vikunja-agent-mcp",
		},
		{
			name:       "claude_plugin_dir",
			exe:        "/var/lib/alex/.claude/plugins/vikunja-agent-mcp/bin/vikunja-agent-mcp",
			fileExists: noFiles,
			wantMethod: "claude_plugin",
			wantHint:   "claude plugin marketplace update vikunja-agent-mcp && claude plugin update vikunja-agent-mcp@vikunja-agent-mcp",
		},
		{
			name:       "homebrew_macos",
			exe:        strings.Join([]string{"", "opt", "homebrew", "Cellar", "vikunja-agent-mcp", "0.4.0", "bin", "vikunja-agent-mcp"}, "/"),
			fileExists: noFiles,
			wantMethod: "homebrew",
			wantHint:   "brew upgrade vikunja-agent-mcp",
		},
		{
			name:       "homebrew_linux",
			exe:        strings.Join([]string{"", "home", "linuxbrew", ".linuxbrew", "bin", "vikunja-agent-mcp"}, "/"),
			fileExists: noFiles,
			wantMethod: "homebrew",
			wantHint:   "brew upgrade vikunja-agent-mcp",
		},
		{
			name:       "nix_store",
			exe:        "/nix/store/0123456789abcdef-vikunja-agent-mcp/bin/vikunja-agent-mcp",
			fileExists: noFiles,
			wantMethod: "nix",
			wantHint:   "Nix",
		},
		{
			name:       "standalone_linux",
			exe:        "/usr/local/bin/vikunja-agent-mcp",
			fileExists: noFiles,
			wantMethod: "standalone",
			wantHint:   "@v1.2.3",
		},
		{
			name:       "standalone_windows",
			exe:        `C:\Users\alex\bin\vikunja-agent-mcp.exe`,
			fileExists: noFiles,
			wantMethod: "standalone",
			wantHint:   "@v1.2.3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			method, cmd := detectInstallMethod(tc.exe, tc.fileExists, noEnvironment, "1.2.3")
			if method != tc.wantMethod {
				t.Errorf("method=%q, want %q", method, tc.wantMethod)
			}
			if !strings.Contains(cmd, tc.wantHint) {
				t.Errorf("command=%q missing %q", cmd, tc.wantHint)
			}
		})
	}
}

// On Windows, uv and pipx copy the program out of the tool environment. In env, "~" is the home.
func TestDetectInstallMethodOfACopy(t *testing.T) {
	const (
		bin       = ".local/bin"
		uvTool    = "AppData/Roaming/uv/data/tools/vikunja-agent-mcp/uv-receipt.toml"
		pipxTool  = "AppData/Local/pipx/pipx/venvs/vikunja-agent-mcp/pipx_metadata.json"
		both      = uvUpgradeCommand + ", or " + pipxUpgradeCommand
		otherTool = "AppData/Roaming/uv/data/tools/ruff/uv-receipt.toml"
	)
	for name, one := range map[string]struct {
		bin          string
		files        []string
		env          map[string]string
		method, hint string
	}{
		"uv":                       {bin, []string{uvTool}, nil, "uv_tool", uvUpgradeCommand},
		"uv, its own directories":  {"programs", []string{"tools/vikunja-agent-mcp/uv-receipt.toml"}, map[string]string{"UV_TOOL_DIR": "~/tools", "UV_TOOL_BIN_DIR": "~/programs"}, "uv_tool", uvUpgradeCommand},
		"uv, XDG_BIN_HOME":         {"programs", []string{uvTool}, map[string]string{"XDG_BIN_HOME": "~/programs"}, "uv_tool", uvUpgradeCommand},
		"uv, XDG_DATA_HOME":        {"xdg/bin", []string{uvTool, "xdg/data/file"}, map[string]string{"XDG_DATA_HOME": "~/xdg/data"}, "uv_tool", uvUpgradeCommand},
		"pipx":                     {bin, []string{pipxTool}, nil, "pipx", pipxUpgradeCommand},
		"pipx, older home":         {bin, []string{"pipx/venvs/vikunja-agent-mcp/pipx_metadata.json"}, nil, "pipx", pipxUpgradeCommand},
		"pipx, oldest home":        {bin, []string{".local/pipx/venvs/vikunja-agent-mcp/pipx_metadata.json"}, nil, "pipx", pipxUpgradeCommand},
		"pipx, its own home":       {"programs", []string{"own/venvs/vikunja-agent-mcp/pipx_metadata.json"}, map[string]string{"PIPX_HOME": "~/own", "PIPX_BIN_DIR": "~/programs"}, "pipx", pipxUpgradeCommand},
		"uv and pipx":              {bin, []string{uvTool, pipxTool}, nil, "standalone", both},
		"no tool environment":      {bin, nil, nil, "standalone", "go install"},
		"uv has another tool":      {bin, []string{otherTool}, nil, "standalone", "go install"},
		"the program is elsewhere": {"downloads", []string{uvTool, pipxTool, bin + "/file"}, nil, "standalone", "go install"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			exe := filepath.Join(home, one.bin, "vikunja-agent-mcp.exe")
			for _, file := range append(one.files, filepath.Join(one.bin, "vikunja-agent-mcp.exe")) {
				path := filepath.Join(home, file)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := map[string]string{
				"USERPROFILE": home, "APPDATA": filepath.Join(home, "AppData/Roaming"), "LOCALAPPDATA": filepath.Join(home, "AppData/Local"),
			}
			for key, value := range one.env {
				env[key] = strings.Replace(value, "~", home, 1)
			}
			// Without the marker files, so that the test also runs in a container.
			exists := func(path string) bool { return strings.HasPrefix(path, home) && pathExists(path) }
			method, hint := detectInstallMethod(exe, exists, func(key string) string { return env[key] }, "1.2.3")
			if method != one.method || !strings.Contains(hint, one.hint) {
				t.Errorf("got %q and %q, want %q and %q", method, hint, one.method, one.hint)
			}
		})
	}
}

// CI and image builds check a config without a secret, so a missing token is a warning only.
func TestCheckConfigWarnsAboutAMissingToken(t *testing.T) {
	actors := write(t, "actors.toml",
		"[actors.alex]\ntoken_env = 'FIRST'\n[actors.kim]\ntoken_env = 'FIRST'\n[actors.sam]\ntoken_env = 'SECOND'\n")
	for name, tc := range map[string]struct {
		env  map[string]string
		want []string // One for each warning.
	}{
		"no token":     {nil, []string{"set VIKUNJA_TOKEN"}},
		"each once":    {map[string]string{"VIKUNJA_MCP_CONFIG": actors}, []string{"set FIRST", "set SECOND"}},
		"one is set":   {map[string]string{"VIKUNJA_MCP_CONFIG": actors, "FIRST": "synthetic-token"}, []string{"set SECOND"}},
		"a pin":        {map[string]string{"VIKUNJA_MCP_CONFIG": actors, "VIKUNJA_MCP_PINNED_ACTOR": "sam"}, []string{"set SECOND"}},
		"a set pin":    {map[string]string{"VIKUNJA_MCP_CONFIG": actors, "VIKUNJA_MCP_PINNED_ACTOR": "sam", "SECOND": "synthetic-token"}, nil},
		"a token file": {map[string]string{"VIKUNJA_TOKEN_FILE": write(t, "token", "synthetic-token")}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := runCheckConfig(nil, from(tc.env), &stdout, &stderr); code != 0 || stdout.String() != "config ok (transport=stdio)\n" {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			lines := slices.Collect(strings.Lines(stderr.String()))
			if len(lines) != len(tc.want) {
				t.Fatalf("got %q, want %d warnings", lines, len(tc.want))
			}
			for i, want := range tc.want {
				if !strings.HasPrefix(lines[i], "check-config: warning: no API token for actor ") || !strings.Contains(lines[i], want) {
					t.Errorf("got %q, want %q", lines[i], want)
				}
			}
		})
	}
}
