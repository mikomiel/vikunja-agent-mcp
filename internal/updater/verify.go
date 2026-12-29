package updater

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	// ImageRepository is the pinned GHCR image repository for vikunja-agent-mcp.
	ImageRepository = "ghcr.io/mikomiel/vikunja-agent-mcp"
	// RepoSlug is the pinned GitHub repository verified by gh attestation verify.
	RepoSlug = "mikomiel/vikunja-agent-mcp"
	// SignerWorkflow is the pinned release workflow expected in build provenance.
	SignerWorkflow = "mikomiel/vikunja-agent-mcp/.github/workflows/release.yml"
	// CurrentTag is the local image tag run by the Quadlet unit.
	CurrentTag = "localhost/vikunja-agent-mcp:current"
	// PreviousTag is the local image tag retained for rollback.
	PreviousTag = "localhost/vikunja-agent-mcp:previous"
	// ReleaseTagURLPrefix builds the release notes link for a version X.Y.Z.
	ReleaseTagURLPrefix = "https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/v"

	ghTimeout = 60 * time.Second
)

var (
	versionPattern = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)
	digestPattern  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	hex64Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidateVersion checks that raw is a plain semantic version X.Y.Z without a v prefix.
func ValidateVersion(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if strings.HasPrefix(v, "v") && versionPattern.MatchString(strings.TrimPrefix(v, "v")) {
		return "", fmt.Errorf("version %q must not include a leading \"v\" (use %q)", v, strings.TrimPrefix(v, "v"))
	}
	if !versionPattern.MatchString(v) {
		return "", fmt.Errorf("invalid version %q: expected X.Y.Z", raw)
	}
	return v, nil
}

// ValidateDigest checks that raw is a lowercase sha256 manifest digest.
func ValidateDigest(raw string) (string, error) {
	d := strings.TrimSpace(raw)
	if !digestPattern.MatchString(d) {
		return "", fmt.Errorf("invalid digest %q: expected sha256:<64 lowercase hex chars>", raw)
	}
	return d, nil
}

type attestationEntry struct {
	VerificationResult struct {
		Statement struct {
			Subject []struct {
				Name   string            `json:"name"`
				Digest map[string]string `json:"digest"`
			} `json:"subject"`
		} `json:"statement"`
	} `json:"verificationResult"`
}

// verifyAttestation resolves and cryptographically verifies the OCI image for version
// using pinned repository, signer workflow, and source tag constraints. No caller flag
// can disable or weaken these constraints.
func verifyAttestation(
	ctx context.Context,
	runner CommandRunner,
	env func(string) (string, bool),
	redactor *Redactor,
	version string,
	expectedDigest string,
) (string, error) {
	imageRef := "oci://" + ImageRepository + ":" + version
	sourceRef := "refs/tags/v" + version
	args := []string{
		"attestation", "verify", imageRef,
		"--repo", RepoSlug,
		"--bundle-from-oci",
		"--signer-workflow", SignerWorkflow,
		"--source-ref", sourceRef,
		"--format", "json",
	}
	res, err := runner.Run(ctx, CommandSpec{
		Name:    "gh",
		Args:    args,
		Env:     ghEnv(env, redactor),
		Timeout: ghTimeout,
	})
	if err != nil {
		return "", commandError(redactor, "gh attestation verify", res, err)
	}

	digest, err := parseVerifiedDigest(res.Stdout)
	if err != nil {
		return "", fmt.Errorf("verify attestation output: %w", err)
	}
	if expectedDigest != "" && digest != expectedDigest {
		return "", fmt.Errorf("digest mismatch: %s:%s resolved to %s, expected %s",
			ImageRepository, version, digest, expectedDigest)
	}
	return digest, nil
}

func parseVerifiedDigest(payload []byte) (string, error) {
	var entries []attestationEntry
	// External CLI output contains additional bundle/predicate fields, so unknown members are accepted.
	if err := json.Unmarshal(payload, &entries); err != nil {
		return "", fmt.Errorf("decode JSON: %w", err)
	}
	if len(entries) == 0 {
		return "", errors.New("no verified attestations returned")
	}

	found := make(map[string]struct{})
	for _, entry := range entries {
		for _, subject := range entry.VerificationResult.Statement.Subject {
			if subject.Name != ImageRepository {
				continue
			}
			hex := strings.ToLower(strings.TrimSpace(subject.Digest["sha256"]))
			if !hex64Pattern.MatchString(hex) {
				continue
			}
			found["sha256:"+hex] = struct{}{}
		}
	}
	if len(found) == 0 {
		return "", fmt.Errorf("no attestation subject matched %s with a valid sha256 digest", ImageRepository)
	}
	if len(found) > 1 {
		return "", fmt.Errorf("multiple distinct attested digests found for %s", ImageRepository)
	}
	for digest := range found {
		return digest, nil
	}
	return "", errors.New("no digest found")
}
