package updater

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	healthRequestTimeout = 15 * time.Second
	maxHealthBodyBytes   = 1024
)

var safeReadyCodePattern = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

// ValidateHealthURL ensures the health probe URL is plain loopback HTTP with no
// userinfo, query, or fragment so bearer tokens are never sent off-host.
func ValidateHealthURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", fmt.Errorf("invalid health URL %q: expected loopback http://host[:port]", raw)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", fmt.Errorf("invalid health URL %q: unexpected path %q", raw, parsed.Path)
	}
	host := parsed.Hostname()
	ip, ipErr := netip.ParseAddr(host)
	if !strings.EqualFold(host, "localhost") && (ipErr != nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("invalid health URL %q: host must be loopback", raw)
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func newHealthClient() *http.Client {
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.Proxy = nil
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		tlsCfg := transport.TLSClientConfig.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		transport.TLSClientConfig = tlsCfg
	}
	return &http.Client{
		Timeout:   healthRequestTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirects are refused")
		},
	}
}

func checkHealthEndpoint(
	ctx context.Context,
	client *http.Client,
	redactor *Redactor,
	baseURL, path, authToken string,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return fmt.Errorf("build %s request: %w", path, err)
	}
	if authToken != "" {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s request failed: %s", path, redactor.String(err.Error()))
	}
	defer func() {
		// Read-only response body; drain limit already bounded.
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHealthBodyBytes+1))
	if err != nil {
		return fmt.Errorf("%s read body: %s", path, redactor.String(err.Error()))
	}
	if len(body) > maxHealthBodyBytes {
		return fmt.Errorf("%s returned oversized response body", path)
	}
	text := strings.TrimSpace(string(body))
	if resp.StatusCode != http.StatusOK {
		redacted := redactor.String(text)
		if path == "/readyz" && safeReadyCodePattern.MatchString(redacted) {
			return fmt.Errorf("%s returned HTTP %d (%s)", path, resp.StatusCode, redacted)
		}
		return fmt.Errorf("%s returned HTTP %d", path, resp.StatusCode)
	}
	if text != "ok" {
		return fmt.Errorf("%s returned unexpected body", path)
	}
	return nil
}

func waitHealthy(
	ctx context.Context,
	client *http.Client,
	redactor *Redactor,
	baseURL, authToken string,
	timeout, interval time.Duration,
) error {
	if interval <= 0 {
		interval = time.Second
	}
	deadlineCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var lastErr error
	recordErr := func(err error) {
		// Do not let an in-flight probe canceled by deadlineCtx clobber a prior concrete failure.
		if lastErr == nil || deadlineCtx.Err() == nil {
			lastErr = err
		}
	}
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-deadlineCtx.Done():
			if lastErr != nil {
				return fmt.Errorf("service did not become healthy and ready within %s: %w", timeout, lastErr)
			}
			return fmt.Errorf("service did not become healthy and ready within %s: %w", timeout, deadlineCtx.Err())
		case <-timer.C:
			if err := checkHealthEndpoint(deadlineCtx, client, redactor, baseURL, "/healthz", ""); err != nil {
				recordErr(err)
			} else if err := checkHealthEndpoint(deadlineCtx, client, redactor, baseURL, "/readyz", authToken); err != nil {
				recordErr(err)
			} else {
				return nil
			}
			timer.Reset(interval)
		}
	}
}
