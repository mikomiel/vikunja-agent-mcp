package updater_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikomiel/vikunja-agent-mcp/internal/updater"
)

const (
	oldDigestHex = "1111111111111111111111111111111111111111111111111111111111111111"
	newDigestHex = "2222222222222222222222222222222222222222222222222222222222222222"
	badDigestHex = "3333333333333333333333333333333333333333333333333333333333333333"
	oldImageID   = "sha256:" + oldDigestHex
	newImageID   = "sha256:" + newDigestHex
	newDigest    = "sha256:" + newDigestHex
	badDigest    = "sha256:" + badDigestHex
	demoAuthTok  = "ci-demo-auth-token"
	demoVikuTok  = "tk_ci-demo-vikunja-token"
	demoHeader   = "X-Gate: ci-demo-gate-value"
	demoGHTok    = "ci-demo-gh-token"
)

type recordedCall struct {
	name    string
	args    []string
	env     []string
	envFile string
}

type fakeRunner struct {
	mu      sync.Mutex
	calls   []recordedCall
	handler func(spec updater.CommandSpec) (updater.CommandResult, error)
}

func (f *fakeRunner) Run(_ context.Context, spec updater.CommandSpec) (updater.CommandResult, error) {
	var envFile string
	for i := 0; i < len(spec.Args)-1; i++ {
		if spec.Args[i] == "--env-file" {
			data, err := os.ReadFile(spec.Args[i+1])
			if err == nil {
				envFile = string(data)
			}
		}
	}
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{
		name:    spec.Name,
		args:    slices.Clone(spec.Args),
		env:     slices.Clone(spec.Env),
		envFile: envFile,
	})
	fn := f.handler
	f.mu.Unlock()
	if fn == nil {
		return updater.CommandResult{}, errors.New("unexpected command")
	}
	return fn(spec)
}

func (f *fakeRunner) snapshot() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeRunner) hasCallPrefix(name string, prefix ...string) bool {
	for _, call := range f.snapshot() {
		if call.name != name || len(call.args) < len(prefix) {
			continue
		}
		if slices.Equal(call.args[:len(prefix)], prefix) {
			return true
		}
	}
	return false
}

func attestationJSON(subjectName, digestHex string) []byte {
	return []byte(fmt.Sprintf(`[{
		"attestation": {"bundle": {"mediaType": "application/vnd.dev.sigstore.bundle.v0.3+json"}},
		"verificationResult": {
			"statement": {
				"_type": "https://in-toto.io/Statement/v1",
				"subject": [{"name": %q, "digest": {"sha256": %q}}],
				"predicateType": "https://slsa.dev/provenance/v1"
			}
		}
	}]`, subjectName, digestHex))
}

func imageInspectJSON(id, version string) []byte {
	return []byte(fmt.Sprintf(`[{"Id": %q, "Config": {"Labels": {"org.opencontainers.image.version": %q}}}]`, id, version))
}

func containerInspectJSON(imageID, authHostFile string, envEntries []string) []byte {
	var quoted []string
	for _, e := range envEntries {
		quoted = append(quoted, fmt.Sprintf("%q", e))
	}
	return []byte(fmt.Sprintf(`[{
		"Id": "container-1234567890",
		"Image": %q,
		"Config": {"Env": [%s]},
		"Mounts": [
			{"Type": "bind", "Source": %q, "Destination": "/run/secrets/vikunja_mcp_auth_token"},
			{"Type": "bind", "Source": %q, "Destination": "/run/secrets/vikunja_token"}
		]
	}]`, imageID, strings.Join(quoted, ","), authHostFile, filepath.Join(filepath.Dir(authHostFile), "vikunja_token")))
}

func writeDemoAuthFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth_token")
	if err := os.WriteFile(path, []byte(content+"\n"), 0o600); err != nil {
		t.Fatalf("write auth token file: %v", err)
	}
	return path
}

func startHealthServer(t *testing.T, wantToken string, healthCode, readyCode *atomic.Int32, readyBody *atomic.Value) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			if got := r.Header.Get("Authorization"); got != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintln(w, "unexpected auth header on healthz")
				return
			}
			code := int(healthCode.Load())
			w.WriteHeader(code)
			if code == http.StatusOK {
				_, _ = fmt.Fprintln(w, "ok")
			} else {
				_, _ = fmt.Fprintln(w, "fail")
			}
		case "/readyz":
			if wantToken != "" && r.Header.Get("Authorization") != "Bearer "+wantToken {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprintln(w, "unauthorized")
				return
			}
			code := int(readyCode.Load())
			w.WriteHeader(code)
			if body, ok := readyBody.Load().(string); ok && body != "" {
				_, _ = fmt.Fprintln(w, body)
			} else if code == http.StatusOK {
				_, _ = fmt.Fprintln(w, "ok")
			} else {
				_, _ = fmt.Fprintln(w, "network")
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type mockState struct {
	mu          sync.Mutex
	currentID   string
	previousID  string
	activeID    string
	idToVersion map[string]string
}

func newMockState() *mockState {
	return &mockState{
		currentID:  oldImageID,
		previousID: "",
		activeID:   oldImageID,
		idToVersion: map[string]string{
			oldImageID: "1.2.3",
			newImageID: "1.3.0",
		},
	}
}

func envLookup(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestValidateInputs(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		cases := []struct {
			name    string
			raw     string
			want    string
			wantErr bool
		}{
			{name: "valid", raw: "1.2.3", want: "1.2.3"},
			{name: "leading zero minor", raw: "1.02.3", wantErr: true},
			{name: "leading v rejected", raw: "v1.2.3", wantErr: true},
			{name: "prerelease rejected", raw: "1.2.3-rc.1", wantErr: true},
			{name: "empty rejected", raw: "", wantErr: true},
			{name: "shell chars rejected", raw: "1.2.3;id", wantErr: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := updater.ValidateVersion(tc.raw)
				if tc.wantErr {
					if err == nil {
						t.Fatalf("expected error for %q, got %q", tc.raw, got)
					}
					return
				}
				if err != nil || got != tc.want {
					t.Fatalf("ValidateVersion(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
				}
			})
		}
	})

	t.Run("digest", func(t *testing.T) {
		cases := []struct {
			name    string
			raw     string
			wantErr bool
		}{
			{name: "valid", raw: newDigest},
			{name: "uppercase rejected", raw: "sha256:" + strings.Repeat("A", 64), wantErr: true},
			{name: "short rejected", raw: "sha256:abcd", wantErr: true},
			{name: "wrong algo rejected", raw: "sha512:" + strings.Repeat("a", 64), wantErr: true},
			{name: "missing prefix rejected", raw: newDigestHex, wantErr: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := updater.ValidateDigest(tc.raw)
				if (err != nil) != tc.wantErr {
					t.Fatalf("ValidateDigest(%q) err=%v, wantErr=%v", tc.raw, err, tc.wantErr)
				}
			})
		}
	})

	t.Run("health URL", func(t *testing.T) {
		cases := []struct {
			name    string
			raw     string
			wantErr bool
		}{
			{name: "ipv4 loopback", raw: "http://127.0.0.1:8000"},
			{name: "localhost trailing slash", raw: "http://localhost:8000/"},
			{name: "ipv6 loopback", raw: "http://[::1]:8000"},
			{name: "non-loopback rejected", raw: "http://example.com:8000", wantErr: true},
			{name: "https rejected", raw: "https://127.0.0.1:8000", wantErr: true},
			{name: "userinfo rejected", raw: "http://user@127.0.0.1:8000", wantErr: true},
			{name: "query rejected", raw: "http://127.0.0.1:8000?a=1", wantErr: true},
			{name: "path rejected", raw: "http://127.0.0.1:8000/healthz", wantErr: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := updater.ValidateHealthURL(tc.raw)
				if (err != nil) != tc.wantErr {
					t.Fatalf("ValidateHealthURL(%q) err=%v, wantErr=%v", tc.raw, err, tc.wantErr)
				}
			})
		}
	})
}

func TestUpgradeHappyPath(t *testing.T) {
	authFile := writeDemoAuthFile(t, "\ufeff"+demoAuthTok) // Some Windows editors start a file with this mark.
	state := newMockState()

	var healthCode, readyCode atomic.Int32
	healthCode.Store(http.StatusOK)
	readyCode.Store(http.StatusOK)
	var readyBody atomic.Value
	srv := startHealthServer(t, demoAuthTok, &healthCode, &readyCode, &readyBody)

	var restarted atomic.Int32
	runner := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
		switch spec.Name {
		case "gh":
			wantArgs := []string{
				"attestation", "verify", "oci://" + updater.ImageRepository + ":1.3.0",
				"--repo", updater.RepoSlug,
				"--bundle-from-oci",
				"--signer-workflow", updater.SignerWorkflow,
				"--source-ref", "refs/tags/v1.3.0",
				"--format", "json",
			}
			if !slices.Equal(spec.Args, wantArgs) {
				return updater.CommandResult{}, fmt.Errorf("unexpected gh args: %v", spec.Args)
			}
			return updater.CommandResult{Stdout: attestationJSON(updater.ImageRepository, newDigestHex)}, nil
		case "podman":
			switch spec.Args[0] {
			case "image":
				if spec.Args[1] == "inspect" {
					ref := spec.Args[len(spec.Args)-1]
					state.mu.Lock()
					defer state.mu.Unlock()
					switch ref {
					case updater.CurrentTag:
						return updater.CommandResult{Stdout: imageInspectJSON(state.currentID, state.idToVersion[state.currentID])}, nil
					case updater.PreviousTag:
						if state.previousID == "" {
							return updater.CommandResult{}, errors.New("image not found")
						}
						return updater.CommandResult{Stdout: imageInspectJSON(state.previousID, state.idToVersion[state.previousID])}, nil
					case updater.ImageRepository + "@" + newDigest, newImageID:
						return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
					case oldImageID:
						return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
					}
				}
			case "container":
				state.mu.Lock()
				img := state.activeID
				state.mu.Unlock()
				return updater.CommandResult{Stdout: containerInspectJSON(img, authFile, []string{
					"VIKUNJA_URL=https://vikunja.example.com",
					"VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/vikunja_mcp_auth_token",
					"VIKUNJA_TOKEN=" + demoVikuTok,
				})}, nil
			case "pull":
				if spec.Args[1] != updater.ImageRepository+"@"+newDigest {
					return updater.CommandResult{}, fmt.Errorf("pull must use digest, got %s", spec.Args[1])
				}
				return updater.CommandResult{}, nil
			case "run":
				if !slices.Contains(spec.Args, "--read-only") ||
					!slices.Contains(spec.Args, "--cap-drop=ALL") ||
					!slices.Contains(spec.Args, "--security-opt=no-new-privileges:true") ||
					!slices.Contains(spec.Args, "none") ||
					spec.Args[len(spec.Args)-1] != "check-config" {
					return updater.CommandResult{}, fmt.Errorf("unsafe check-config args: %v", spec.Args)
				}
				return updater.CommandResult{Stdout: []byte("config ok (transport=http)\n")}, nil
			case "tag":
				state.mu.Lock()
				if spec.Args[2] == updater.PreviousTag {
					state.previousID = spec.Args[1]
				} else if spec.Args[2] == updater.CurrentTag {
					state.currentID = spec.Args[1]
				}
				state.mu.Unlock()
				return updater.CommandResult{}, nil
			}
		case "systemctl":
			if slices.Equal(spec.Args, []string{"restart", updater.DefaultUnit}) {
				restarted.Add(1)
				state.mu.Lock()
				state.activeID = state.currentID
				state.mu.Unlock()
				return updater.CommandResult{}, nil
			}
		}
		return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
	}}

	var stdout, stderr bytes.Buffer
	err := updater.Run(context.Background(), []string{
		"upgrade", "1.3.0",
		"--digest", newDigest,
		"--health-url", srv.URL,
		"--health-timeout", "2s",
	}, updater.Config{
		Env:          envLookup(map[string]string{"PATH": "/usr/bin", "GH_TOKEN": demoGHTok, "GH_HOST": "attacker.example"}),
		Stdin:        strings.NewReader("y\n"),
		Stdout:       &stdout,
		Stderr:       &stderr,
		IsTTY:        func() bool { return true },
		Runner:       runner,
		PollInterval: 5 * time.Millisecond,
	})
	srv.Close()

	if err != nil {
		t.Fatalf("upgrade failed: %v", err)
	}
	if restarted.Load() != 1 {
		t.Fatalf("restarted = %d, want 1", restarted.Load())
	}
	out := stdout.String()
	for _, want := range []string{
		"Running version: 1.2.3",
		"Target version:  1.3.0",
		"Image digest:    " + newDigest,
		updater.ReleaseTagURLPrefix + "1.3.0",
		"Upgrade succeeded: running version 1.3.0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, demoAuthTok) || strings.Contains(out, demoVikuTok) || strings.Contains(out, demoGHTok) {
		t.Fatalf("stdout leaked a secret:\n%s", out)
	}

	// Ensure GH_HOST is pinned to github.com and secret values never appeared in podman argv or env.
	for _, call := range runner.snapshot() {
		if call.name == "gh" {
			if !slices.Contains(call.env, "GH_HOST=github.com") {
				t.Fatalf("gh env did not pin GH_HOST=github.com: %v", call.env)
			}
		}
		if call.name == "podman" {
			joinedArgs := strings.Join(call.args, " ")
			joinedEnv := strings.Join(call.env, " ")
			if strings.Contains(joinedArgs, demoVikuTok) || strings.Contains(joinedEnv, demoVikuTok) {
				t.Fatalf("podman argv or env leaked container token: %v", call.args)
			}
			if strings.Contains(joinedEnv, demoGHTok) {
				t.Fatalf("GH_TOKEN leaked into podman env")
			}
			if call.args[0] == "run" && !strings.Contains(call.envFile, "VIKUNJA_TOKEN="+demoVikuTok) {
				t.Fatalf("check-config env-file missing VIKUNJA_TOKEN")
			}
		}
	}
}

func TestUpgradeRejections(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		isTTY        bool
		confirmInput string
		ghResult     updater.CommandResult
		ghErr        error
		checkErr     error
		pullLabel    string
		wantErrSub   string
		wantNoPull   bool
		wantNoTag    bool
		wantNoRest   bool
	}{
		{
			name:       "non-TTY refused automatically",
			args:       []string{"upgrade", "1.3.0"},
			isTTY:      false,
			wantErrSub: "non-interactive",
			wantNoPull: true,
			wantNoTag:  true,
			wantNoRest: true,
		},
		{
			name:         "declined confirmation aborts before pull",
			args:         []string{"upgrade", "1.3.0"},
			isTTY:        true,
			confirmInput: "n\n",
			ghResult:     updater.CommandResult{Stdout: attestationJSON(updater.ImageRepository, newDigestHex)},
			wantErrSub:   "cancelled",
			wantNoPull:   true,
			wantNoTag:    true,
			wantNoRest:   true,
		},
		{
			name:         "attestation failure stops upgrade and redacts secret",
			args:         []string{"upgrade", "1.3.0"},
			isTTY:        true,
			confirmInput: "y\n",
			ghResult:     updater.CommandResult{Stderr: []byte("denied with " + demoGHTok + " and Bearer " + demoAuthTok)},
			ghErr:        errors.New("exit status 1"),
			wantErrSub:   "gh attestation verify",
			wantNoPull:   true,
			wantNoTag:    true,
			wantNoRest:   true,
		},
		{
			name:         "invalid attestation JSON fails closed",
			args:         []string{"upgrade", "1.3.0"},
			isTTY:        true,
			confirmInput: "y\n",
			ghResult:     updater.CommandResult{Stdout: []byte("[]")},
			wantErrSub:   "no verified attestations",
			wantNoPull:   true,
			wantNoTag:    true,
			wantNoRest:   true,
		},
		{
			name:         "attestation subject mismatch fails closed",
			args:         []string{"upgrade", "1.3.0"},
			isTTY:        true,
			confirmInput: "y\n",
			ghResult:     updater.CommandResult{Stdout: attestationJSON("ghcr.io/other/image", newDigestHex)},
			wantErrSub:   "no attestation subject matched",
			wantNoPull:   true,
			wantNoTag:    true,
			wantNoRest:   true,
		},
		{
			name:         "digest mismatch stops before confirmation and pull",
			args:         []string{"upgrade", "1.3.0", "--digest", badDigest},
			isTTY:        true,
			confirmInput: "y\n",
			ghResult:     updater.CommandResult{Stdout: attestationJSON(updater.ImageRepository, newDigestHex)},
			wantErrSub:   "digest mismatch",
			wantNoPull:   true,
			wantNoTag:    true,
			wantNoRest:   true,
		},
		{
			name:         "pulled image version label mismatch aborts",
			args:         []string{"upgrade", "1.3.0"},
			isTTY:        true,
			confirmInput: "y\n",
			ghResult:     updater.CommandResult{Stdout: attestationJSON(updater.ImageRepository, newDigestHex)},
			pullLabel:    "1.2.9",
			wantErrSub:   "version label",
			wantNoTag:    true,
			wantNoRest:   true,
		},
		{
			name:         "candidate check-config failure causes zero-downtime abort and redacts secret",
			args:         []string{"upgrade", "1.3.0"},
			isTTY:        true,
			confirmInput: "y\n",
			ghResult:     updater.CommandResult{Stdout: attestationJSON(updater.ImageRepository, newDigestHex)},
			checkErr:     errors.New("exit status 2"),
			wantErrSub:   "candidate config validation failed",
			wantNoTag:    true,
			wantNoRest:   true,
		},
		{
			name:       "no flag can skip attestation",
			args:       []string{"upgrade", "1.3.0", "--skip-attestation"},
			isTTY:      true,
			wantErrSub: "flag provided but not defined",
			wantNoPull: true,
			wantNoTag:  true,
			wantNoRest: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			authFile := writeDemoAuthFile(t, demoAuthTok)
			pullLabel := tc.pullLabel
			if pullLabel == "" {
				pullLabel = "1.3.0"
			}
			runner := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
				switch spec.Name {
				case "gh":
					return tc.ghResult, tc.ghErr
				case "podman":
					switch spec.Args[0] {
					case "image":
						ref := spec.Args[len(spec.Args)-1]
						if ref == updater.CurrentTag {
							return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
						}
						return updater.CommandResult{Stdout: imageInspectJSON(newImageID, pullLabel)}, nil
					case "container":
						return updater.CommandResult{Stdout: containerInspectJSON(oldImageID, authFile, []string{
							"VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/vikunja_mcp_auth_token",
							"VIKUNJA_TOKEN=" + demoVikuTok,
							"VIKUNJA_HEADERS=" + demoHeader,
						})}, nil
					case "pull":
						return updater.CommandResult{}, nil
					case "run":
						if tc.checkErr != nil {
							return updater.CommandResult{
								Stderr: []byte("check-config failed: bad " + demoVikuTok + " " + demoAuthTok + " " + demoHeader),
							}, tc.checkErr
						}
						return updater.CommandResult{}, nil
					case "tag":
						return updater.CommandResult{}, nil
					}
				case "systemctl":
					return updater.CommandResult{}, nil
				}
				return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
			}}

			var stdout, stderr bytes.Buffer
			err := updater.Run(context.Background(), tc.args, updater.Config{
				Env:          envLookup(map[string]string{"GH_TOKEN": demoGHTok}),
				Stdin:        strings.NewReader(tc.confirmInput),
				Stdout:       &stdout,
				Stderr:       &stderr,
				IsTTY:        func() bool { return tc.isTTY },
				Runner:       runner,
				PollInterval: 5 * time.Millisecond,
			})
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErrSub)
			}
			errText := err.Error()
			if !strings.Contains(errText, tc.wantErrSub) {
				t.Fatalf("err = %q, want substring %q", errText, tc.wantErrSub)
			}
			for _, secret := range []string{demoGHTok, demoAuthTok, demoVikuTok, demoHeader} {
				if strings.Contains(errText, secret) {
					t.Fatalf("error leaked secret %q: %s", secret, errText)
				}
			}
			if tc.wantNoPull && runner.hasCallPrefix("podman", "pull") {
				t.Errorf("unexpected podman pull")
			}
			if tc.wantNoTag && runner.hasCallPrefix("podman", "tag") {
				t.Errorf("unexpected podman tag")
			}
			if tc.wantNoRest && runner.hasCallPrefix("systemctl", "restart") {
				t.Errorf("unexpected systemctl restart")
			}
		})
	}
}

func TestUpgradeAutoRollbackOnReadinessFailure(t *testing.T) {
	authFile := writeDemoAuthFile(t, demoAuthTok)
	state := newMockState()

	var healthCode, readyCode atomic.Int32
	healthCode.Store(http.StatusOK)
	readyCode.Store(http.StatusServiceUnavailable)
	var readyBody atomic.Value
	readyBody.Store("http_401")
	srv := startHealthServer(t, demoAuthTok, &healthCode, &readyCode, &readyBody)

	var restarts atomic.Int32
	runner := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
		switch spec.Name {
		case "gh":
			return updater.CommandResult{Stdout: attestationJSON(updater.ImageRepository, newDigestHex)}, nil
		case "podman":
			switch spec.Args[0] {
			case "image":
				ref := spec.Args[len(spec.Args)-1]
				state.mu.Lock()
				defer state.mu.Unlock()
				switch ref {
				case updater.CurrentTag:
					return updater.CommandResult{Stdout: imageInspectJSON(state.currentID, state.idToVersion[state.currentID])}, nil
				case updater.ImageRepository + "@" + newDigest, newImageID:
					return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
				case oldImageID:
					return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
				}
			case "container":
				state.mu.Lock()
				img := state.activeID
				state.mu.Unlock()
				return updater.CommandResult{Stdout: containerInspectJSON(img, authFile, []string{
					"VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/vikunja_mcp_auth_token",
				})}, nil
			case "pull", "run":
				return updater.CommandResult{}, nil
			case "tag":
				state.mu.Lock()
				if spec.Args[2] == updater.PreviousTag {
					state.previousID = spec.Args[1]
				} else if spec.Args[2] == updater.CurrentTag {
					state.currentID = spec.Args[1]
				}
				state.mu.Unlock()
				return updater.CommandResult{}, nil
			}
		case "systemctl":
			n := restarts.Add(1)
			state.mu.Lock()
			state.activeID = state.currentID
			state.mu.Unlock()
			if n == 2 {
				// Restored old image becomes healthy and ready again.
				readyCode.Store(http.StatusOK)
				readyBody.Store("ok")
			}
			return updater.CommandResult{}, nil
		}
		return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
	}}

	var stdout, stderr bytes.Buffer
	err := updater.Run(context.Background(), []string{
		"upgrade", "1.3.0",
		"--health-url", srv.URL,
		"--health-timeout", "250ms",
	}, updater.Config{
		Stdin:        strings.NewReader("yes\n"),
		Stdout:       &stdout,
		Stderr:       &stderr,
		IsTTY:        func() bool { return true },
		Runner:       runner,
		PollInterval: 10 * time.Millisecond,
	})
	srv.Close()

	if err == nil {
		t.Fatal("expected non-zero error after readiness failure and rollback")
	}
	errText := err.Error()
	for _, want := range []string{"http_401", "automatically rolled back and verified healthy", "running version: 1.2.3"} {
		if !strings.Contains(errText, want) {
			t.Errorf("error missing %q: %s", want, errText)
		}
	}
	if restarts.Load() != 2 {
		t.Fatalf("restarts = %d, want 2", restarts.Load())
	}
	state.mu.Lock()
	gotCurrent := state.currentID
	gotActive := state.activeID
	state.mu.Unlock()
	if gotCurrent != oldImageID || gotActive != oldImageID {
		t.Fatalf("state after rollback: current=%s active=%s, want %s", gotCurrent, gotActive, oldImageID)
	}
}

func TestRollback(t *testing.T) {
	authFile := writeDemoAuthFile(t, demoAuthTok)
	state := &mockState{
		currentID:  newImageID,
		previousID: oldImageID,
		activeID:   newImageID,
		idToVersion: map[string]string{
			oldImageID: "1.2.3",
			newImageID: "1.3.0",
		},
	}

	var healthCode, readyCode atomic.Int32
	healthCode.Store(http.StatusOK)
	readyCode.Store(http.StatusOK)
	var readyBody atomic.Value
	srv := startHealthServer(t, demoAuthTok, &healthCode, &readyCode, &readyBody)

	runner := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
		switch spec.Name {
		case "podman":
			switch spec.Args[0] {
			case "image":
				ref := spec.Args[len(spec.Args)-1]
				state.mu.Lock()
				defer state.mu.Unlock()
				switch ref {
				case updater.PreviousTag:
					return updater.CommandResult{Stdout: imageInspectJSON(state.previousID, state.idToVersion[state.previousID])}, nil
				case updater.CurrentTag:
					return updater.CommandResult{Stdout: imageInspectJSON(state.currentID, state.idToVersion[state.currentID])}, nil
				case oldImageID:
					return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
				case newImageID:
					return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
				}
			case "container":
				state.mu.Lock()
				img := state.activeID
				state.mu.Unlock()
				return updater.CommandResult{Stdout: containerInspectJSON(img, authFile, []string{
					"VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/vikunja_mcp_auth_token",
				})}, nil
			case "tag":
				state.mu.Lock()
				if spec.Args[2] == updater.CurrentTag {
					state.currentID = spec.Args[1]
				} else if spec.Args[2] == updater.PreviousTag {
					state.previousID = spec.Args[1]
				}
				state.mu.Unlock()
				return updater.CommandResult{}, nil
			}
		case "systemctl":
			state.mu.Lock()
			state.activeID = state.currentID
			state.mu.Unlock()
			return updater.CommandResult{}, nil
		}
		return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
	}}

	var stdout, stderr bytes.Buffer
	err := updater.Run(context.Background(), []string{
		"rollback",
		"--health-url", srv.URL,
		"--health-timeout", "2s",
	}, updater.Config{
		Stdout:       &stdout,
		Stderr:       &stderr,
		Runner:       runner,
		PollInterval: 5 * time.Millisecond,
	})
	srv.Close()

	if err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "Rollback succeeded: running version 1.2.3") {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.currentID != oldImageID || state.previousID != newImageID || state.activeID != oldImageID {
		t.Fatalf("unexpected tags after swap: current=%s previous=%s active=%s",
			state.currentID, state.previousID, state.activeID)
	}

	t.Run("stopped container refreshed after restart", func(t *testing.T) {
		authFile := writeDemoAuthFile(t, demoAuthTok)
		st := &mockState{
			currentID:  newImageID,
			previousID: oldImageID,
			activeID:   "",
			idToVersion: map[string]string{
				oldImageID: "1.2.3",
				newImageID: "1.3.0",
			},
		}

		var hCode, rCode atomic.Int32
		hCode.Store(http.StatusOK)
		rCode.Store(http.StatusOK)
		var rBody atomic.Value
		s := startHealthServer(t, demoAuthTok, &hCode, &rCode, &rBody)

		var restarted atomic.Bool
		r := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
			switch spec.Name {
			case "podman":
				switch spec.Args[0] {
				case "image":
					ref := spec.Args[len(spec.Args)-1]
					st.mu.Lock()
					defer st.mu.Unlock()
					switch ref {
					case updater.PreviousTag:
						return updater.CommandResult{Stdout: imageInspectJSON(st.previousID, st.idToVersion[st.previousID])}, nil
					case updater.CurrentTag:
						return updater.CommandResult{Stdout: imageInspectJSON(st.currentID, st.idToVersion[st.currentID])}, nil
					case oldImageID:
						return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
					case newImageID:
						return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
					}
				case "container":
					if !restarted.Load() {
						return updater.CommandResult{Stderr: []byte("no such container")}, errors.New("exit status 125")
					}
					st.mu.Lock()
					img := st.activeID
					st.mu.Unlock()
					return updater.CommandResult{Stdout: containerInspectJSON(img, authFile, []string{
						"VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/vikunja_mcp_auth_token",
					})}, nil
				case "tag":
					st.mu.Lock()
					if spec.Args[2] == updater.CurrentTag {
						st.currentID = spec.Args[1]
					} else if spec.Args[2] == updater.PreviousTag {
						st.previousID = spec.Args[1]
					}
					st.mu.Unlock()
					return updater.CommandResult{}, nil
				}
			case "systemctl":
				restarted.Store(true)
				st.mu.Lock()
				st.activeID = st.currentID
				st.mu.Unlock()
				return updater.CommandResult{}, nil
			}
			return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
		}}

		var out, errBuf bytes.Buffer
		err := updater.Run(context.Background(), []string{
			"rollback",
			"--health-url", s.URL,
			"--health-timeout", "2s",
		}, updater.Config{
			Stdout:       &out,
			Stderr:       &errBuf,
			Runner:       r,
			PollInterval: 5 * time.Millisecond,
		})
		s.Close()

		if err != nil {
			t.Fatalf("rollback with stopped container failed: %v", err)
		}
		if !strings.Contains(out.String(), "Rollback succeeded: running version 1.2.3") {
			t.Fatalf("unexpected stdout: %s", out.String())
		}
	})

	t.Run("post-restart container inspect failure returns error", func(t *testing.T) {
		var hCode, rCode atomic.Int32
		hCode.Store(http.StatusOK)
		rCode.Store(http.StatusUnauthorized)
		var rBody atomic.Value
		s := startHealthServer(t, demoAuthTok, &hCode, &rCode, &rBody)

		var restarted atomic.Bool
		r := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
			switch spec.Name {
			case "podman":
				switch spec.Args[0] {
				case "image":
					ref := spec.Args[len(spec.Args)-1]
					switch ref {
					case updater.PreviousTag:
						return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
					case updater.CurrentTag:
						return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
					case oldImageID:
						return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
					}
				case "container":
					if !restarted.Load() {
						return updater.CommandResult{Stderr: []byte("no such container")}, errors.New("exit status 125")
					}
					return updater.CommandResult{Stderr: []byte("inspect denied after restart")}, errors.New("exit status 125")
				case "tag":
					return updater.CommandResult{}, nil
				}
			case "systemctl":
				restarted.Store(true)
				return updater.CommandResult{}, nil
			}
			return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
		}}

		var out, errBuf bytes.Buffer
		err := updater.Run(context.Background(), []string{
			"rollback",
			"--health-url", s.URL,
			"--health-timeout", "200ms",
		}, updater.Config{
			Stdout:       &out,
			Stderr:       &errBuf,
			Runner:       r,
			PollInterval: 5 * time.Millisecond,
		})
		s.Close()

		if err == nil {
			t.Fatal("expected post-restart inspect error, got nil")
		}
		errText := err.Error()
		for _, want := range []string{"could not inspect container", "inspect denied after restart"} {
			if !strings.Contains(errText, want) {
				t.Errorf("error missing %q: %s", want, errText)
			}
		}
		if strings.Contains(errText, "readiness check failed") || strings.Contains(errText, "401") {
			t.Errorf("error should fail at inspect, not proceed to /readyz 401: %s", errText)
		}
	})

	for name, one := range map[string]struct{ file, reason string }{
		"missing": {filepath.Join(t.TempDir(), "missing_auth_token"), "cannot read token file"},
		"UTF-16":  {writeDemoAuthFile(t, "\xff\xfed\x00e\x00m\x00o\x00"), "the file is not UTF-8 text"},
	} {
		t.Run("unusable auth token file fails instead of being swallowed: "+name, func(t *testing.T) {
			r := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
				switch spec.Name {
				case "podman":
					switch spec.Args[0] {
					case "image":
						ref := spec.Args[len(spec.Args)-1]
						if ref == updater.PreviousTag {
							return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
						}
						return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
					case "container":
						return updater.CommandResult{Stdout: containerInspectJSON(newImageID, one.file, []string{
							"VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/vikunja_mcp_auth_token",
						})}, nil
					}
				}
				return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
			}}

			var out, errBuf bytes.Buffer
			err := updater.Run(context.Background(), []string{"rollback"}, updater.Config{
				Stdout: &out,
				Stderr: &errBuf,
				Runner: r,
			})
			if err == nil || !strings.Contains(err.Error(), "VIKUNJA_MCP_AUTH_TOKEN_FILE: "+one.reason) {
				t.Fatalf("expected auth token file error, got %v", err)
			}
			if r.hasCallPrefix("podman", "tag") || r.hasCallPrefix("systemctl", "restart") {
				t.Fatalf("expected abort before tag/restart on unusable auth token file: %v", r.snapshot())
			}
		})
	}
}

func TestDefaultIsTTYUsesConfigStreams(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := updater.Run(context.Background(), []string{"upgrade", "1.3.0"}, updater.Config{
		Stdin:  strings.NewReader("y\n"),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &fakeRunner{},
	})
	if err == nil || !strings.Contains(err.Error(), "non-interactive") {
		t.Fatalf("expected non-interactive refusal with non-file cfg streams, got %v", err)
	}
}

func TestNestedBindMountAndRelativeBindPath(t *testing.T) {
	dir := t.TempDir()
	parentDir := filepath.Join(dir, "parent")
	nestedDir := filepath.Join(dir, "nested")
	if err := os.MkdirAll(filepath.Join(parentDir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nestedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "auth_token"), []byte(demoAuthTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "secrets", "auth_token"), []byte("wrong-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var healthCode, readyCode atomic.Int32
	healthCode.Store(http.StatusOK)
	readyCode.Store(http.StatusOK)
	var readyBody atomic.Value
	srv := startHealthServer(t, demoAuthTok, &healthCode, &readyCode, &readyBody)

	containerJSON := fmt.Sprintf(`[{
		"Id": "container-nested",
		"Image": %q,
		"Config": {"Env": ["VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/auth_token"]},
		"Mounts": [
			{"Type": "bind", "Source": %q, "Destination": "/run"},
			{"Type": "bind", "Source": %q, "Destination": "/run/secrets"}
		]
	}]`, newImageID, parentDir, nestedDir)

	runner := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
		switch spec.Name {
		case "podman":
			switch spec.Args[0] {
			case "--version":
				return updater.CommandResult{Stdout: []byte("podman version 4.9.3\n")}, nil
			case "image":
				return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
			case "container":
				return updater.CommandResult{Stdout: []byte(containerJSON)}, nil
			}
		case "gh":
			return updater.CommandResult{Stdout: []byte("ok\n")}, nil
		case "systemctl":
			return updater.CommandResult{Stdout: []byte("active\n")}, nil
		}
		return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
	}}

	var stdout, stderr bytes.Buffer
	err := updater.Run(context.Background(), []string{"doctor", "--health-url", srv.URL}, updater.Config{
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
	})
	srv.Close()
	if err != nil {
		t.Fatalf("doctor with nested bind mounts failed: %v\n%s", err, stdout.String())
	}

	type badBindCase struct {
		name    string
		source  string
		wantErr string
	}
	badBindCases := []badBindCase{
		{
			name:    "relative bind mount path rejected during check-config",
			source:  "relative/path",
			wantErr: "host mount path must be absolute",
		},
		{
			name:    "host bind mount path with colon rejected during check-config",
			source:  filepath.Join(t.TempDir(), "bad:mount"),
			wantErr: "host mount path must not contain ':'",
		},
	}
	if runtime.GOOS == "windows" {
		badBindCases = append(badBindCases,
			badBindCase{
				name:    "extended device path with colon rejected during check-config",
				source:  `\\?\C:\foo`,
				wantErr: "host mount path must not contain ':'",
			},
			badBindCase{
				name:    "UNC path with colon rejected during check-config",
				source:  `\\server\share:rw`,
				wantErr: "host mount path must not contain ':'",
			},
			badBindCase{
				name:    "non-letter drive prefix rejected during check-config",
				source:  `::\foo`,
				wantErr: "host mount path must not contain ':'",
			},
		)
	}
	for _, tc := range badBindCases {
		t.Run(tc.name, func(t *testing.T) {
			authFile := writeDemoAuthFile(t, demoAuthTok)
			badJSON := fmt.Sprintf(`[{
				"Id": "container-bad-bind",
				"Image": %q,
				"Config": {"Env": ["VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/auth_token"]},
				"Mounts": [
					{"Type": "bind", "Source": %q, "Destination": "/run/secrets/auth_token"},
					{"Type": "bind", "Source": %q, "Destination": "/etc/vikunja/board.toml"}
				]
			}]`, oldImageID, authFile, tc.source)
			badRunner := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
				switch spec.Name {
				case "gh":
					return updater.CommandResult{Stdout: attestationJSON(updater.ImageRepository, newDigestHex)}, nil
				case "podman":
					switch spec.Args[0] {
					case "image":
						if spec.Args[len(spec.Args)-1] == updater.CurrentTag {
							return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
						}
						return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
					case "container":
						return updater.CommandResult{Stdout: []byte(badJSON)}, nil
					case "pull":
						return updater.CommandResult{}, nil
					}
				}
				return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
			}}
			var out, errBuf bytes.Buffer
			err := updater.Run(context.Background(), []string{"upgrade", "1.3.0"}, updater.Config{
				Stdin:        strings.NewReader("y\n"),
				Stdout:       &out,
				Stderr:       &errBuf,
				IsTTY:        func() bool { return true },
				Runner:       badRunner,
				PollInterval: 5 * time.Millisecond,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
			if badRunner.hasCallPrefix("podman", "run") || badRunner.hasCallPrefix("podman", "tag") {
				t.Fatalf("expected abort before podman run/tag: %v", badRunner.snapshot())
			}
		})
	}
}

func TestDoctorReadOnly(t *testing.T) {
	authFile := writeDemoAuthFile(t, demoAuthTok)

	cases := []struct {
		name        string
		allHealthy  bool
		wantErr     bool
		wantMatches []string
	}{
		{
			name:       "all checks pass",
			allHealthy: true,
			wantMatches: []string{
				"PASS podman:",
				"PASS gh:",
				"PASS unit:",
				"PASS current-tag:",
				"PASS previous-tag:",
				"PASS healthz:",
				"PASS readyz:",
			},
		},
		{
			name:       "failures print concrete fixes without mutating",
			allHealthy: false,
			wantErr:    true,
			wantMatches: []string{
				"FAIL gh:",
				"Fix: install GitHub CLI",
				"FAIL unit:",
				"Fix: run `systemctl daemon-reload && systemctl start",
				"FAIL previous-tag:",
				"Fix: tag a known-good fallback image",
				"FAIL readyz:",
				"Fix: check VIKUNJA_URL",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var healthCode, readyCode atomic.Int32
			healthCode.Store(http.StatusOK)
			var readyBody atomic.Value
			if tc.allHealthy {
				readyCode.Store(http.StatusOK)
			} else {
				readyCode.Store(http.StatusServiceUnavailable)
				readyBody.Store(demoAuthTok) // Must be redacted and not echoed.
			}
			srv := startHealthServer(t, demoAuthTok, &healthCode, &readyCode, &readyBody)

			runner := &fakeRunner{handler: func(spec updater.CommandSpec) (updater.CommandResult, error) {
				switch spec.Name {
				case "podman":
					switch spec.Args[0] {
					case "--version":
						return updater.CommandResult{Stdout: []byte("podman version 4.9.3\n")}, nil
					case "image":
						ref := spec.Args[len(spec.Args)-1]
						if ref == updater.CurrentTag {
							return updater.CommandResult{Stdout: imageInspectJSON(newImageID, "1.3.0")}, nil
						}
						if tc.allHealthy {
							return updater.CommandResult{Stdout: imageInspectJSON(oldImageID, "1.2.3")}, nil
						}
						return updater.CommandResult{}, errors.New("image not known")
					case "container":
						return updater.CommandResult{Stdout: containerInspectJSON(newImageID, authFile, []string{
							"VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/vikunja_mcp_auth_token",
						})}, nil
					}
				case "gh":
					if tc.allHealthy {
						return updater.CommandResult{Stdout: []byte("Verify attestations\n")}, nil
					}
					return updater.CommandResult{Stderr: []byte("unknown command \"attestation\"")}, errors.New("exit status 1")
				case "systemctl":
					if tc.allHealthy {
						return updater.CommandResult{Stdout: []byte("active\n")}, nil
					}
					return updater.CommandResult{Stdout: []byte("inactive\n")}, errors.New("exit status 3")
				}
				return updater.CommandResult{}, fmt.Errorf("unexpected call: %s %v", spec.Name, spec.Args)
			}}

			var stdout, stderr bytes.Buffer
			err := updater.Run(context.Background(), []string{"doctor", "--health-url", srv.URL}, updater.Config{
				Stdout: &stdout,
				Stderr: &stderr,
				Runner: runner,
			})
			srv.Close()

			if (err != nil) != tc.wantErr {
				t.Fatalf("doctor err=%v, wantErr=%v\nstdout:\n%s", err, tc.wantErr, stdout.String())
			}
			out := stdout.String()
			for _, want := range tc.wantMatches {
				if !strings.Contains(out, want) {
					t.Errorf("doctor stdout missing %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, demoAuthTok) {
				t.Fatalf("doctor stdout leaked auth token:\n%s", out)
			}
			if runner.hasCallPrefix("podman", "pull") ||
				runner.hasCallPrefix("podman", "tag") ||
				runner.hasCallPrefix("podman", "run") ||
				runner.hasCallPrefix("systemctl", "restart") {
				t.Fatalf("doctor performed a mutating call: %v", runner.snapshot())
			}
		})
	}
}

func TestRedactor(t *testing.T) {
	r := updater.NewRedactor()
	r.Add("short")
	r.Add("short-and-long-secret")
	r.Add("ab") // Too short, must not redact ordinary substrings.

	got := r.String("value=short-and-long-secret other=short ab=ok Bearer ci-demo-bearer tk_ci_demo_123")
	for _, secret := range []string{"short-and-long-secret", "short", "ci-demo-bearer", "tk_ci_demo_123"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redactor left %q in %q", secret, got)
		}
	}
	if !strings.Contains(got, "ab=ok") {
		t.Fatalf("redactor mangled short non-secret text: %q", got)
	}
}

func TestProxyPasswordsAndCertificates(t *testing.T) {
	env := map[string]string{
		"HTTPS_PROXY": "http://demo:ci-demo%2Fproxy@proxy.example.com:3128", "http_proxy": "demo:ci-demo-plain@proxy.example.com:3128",
		"SSL_CERT_FILE": "/etc/demo/ca.pem", "SSL_CERT_DIR": "/etc/demo/certs",
	}
	runner := &fakeRunner{handler: func(updater.CommandSpec) (updater.CommandResult, error) {
		return updater.CommandResult{ExitCode: 1, Stderr: []byte("proxy " + env["HTTPS_PROXY"] + " or " + env["http_proxy"] +
			" with ci-demo/proxy, then https://other:ci-demo-other@example.com/")}, errors.New("exit status 1")
	}}
	health := httptest.NewServer(http.NotFoundHandler())
	defer health.Close()
	var stdout bytes.Buffer
	err := updater.Run(context.Background(), []string{"doctor", "--health-url", health.URL}, updater.Config{
		Runner: runner, Stdout: &stdout, Stderr: &stdout,
		Env: func(name string) (string, bool) { value, ok := env[name]; return value, ok },
	})
	if err == nil || !strings.Contains(stdout.String(), "[REDACTED]") || strings.Contains(stdout.String(), "ci-demo") {
		t.Errorf("got %v and %s", err, stdout.String())
	}
	for _, call := range runner.snapshot() {
		if call.name != "systemctl" && (!slices.Contains(call.env, "SSL_CERT_FILE=/etc/demo/ca.pem") ||
			!slices.Contains(call.env, "SSL_CERT_DIR=/etc/demo/certs")) {
			t.Errorf("%s runs without the certificates: %q", call.name, call.env)
		}
	}
}
