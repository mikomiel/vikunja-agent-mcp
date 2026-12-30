package updater

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	podmanInspectTimeout = 30 * time.Second
	podmanPullTimeout    = 5 * time.Minute
	podmanCheckTimeout   = 30 * time.Second
	podmanTagTimeout     = 30 * time.Second
	versionLabelKey      = "org.opencontainers.image.version"
)

var (
	envKeyPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	imageIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]*$`)
	errAuthToken   = errors.New("load container auth token")
)

type imageInfo struct {
	ID      string
	Version string
}

type containerMount struct {
	Type        string `json:"Type"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

type containerInfo struct {
	ID        string
	ImageID   string
	Env       []envPair
	Mounts    []containerMount
	AuthToken string
}

type envPair struct {
	Key   string
	Value string
}

type imageInspectEntry struct {
	ID     string            `json:"Id"`
	Labels map[string]string `json:"Labels"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
}

type containerInspectEntry struct {
	ID     string `json:"Id"`
	Image  string `json:"Image"`
	Config struct {
		Env []string `json:"Env"`
	} `json:"Config"`
	Mounts []containerMount `json:"Mounts"`
}

func inspectImage(
	ctx context.Context,
	runner CommandRunner,
	env func(string) (string, bool),
	redactor *Redactor,
	ref string,
) (imageInfo, error) {
	res, err := runner.Run(ctx, CommandSpec{
		Name:    "podman",
		Args:    []string{"image", "inspect", "--format", "json", ref},
		Env:     podmanEnv(env),
		Timeout: podmanInspectTimeout,
	})
	if err != nil {
		return imageInfo{}, commandError(redactor, "podman image inspect "+ref, res, err)
	}
	var entries []imageInspectEntry
	if err := json.Unmarshal(res.Stdout, &entries); err != nil {
		return imageInfo{}, fmt.Errorf("parse podman image inspect for %s: %w", ref, err)
	}
	if len(entries) != 1 {
		return imageInfo{}, fmt.Errorf("podman image inspect for %s returned %d entries, expected 1", ref, len(entries))
	}
	id := strings.TrimSpace(entries[0].ID)
	if !imageIDPattern.MatchString(id) {
		return imageInfo{}, fmt.Errorf("podman image inspect for %s returned invalid image ID", ref)
	}
	version := strings.TrimSpace(entries[0].Config.Labels[versionLabelKey])
	if version == "" {
		version = strings.TrimSpace(entries[0].Labels[versionLabelKey])
	}
	return imageInfo{ID: id, Version: version}, nil
}

func inspectContainer(
	ctx context.Context,
	runner CommandRunner,
	env func(string) (string, bool),
	redactor *Redactor,
	containerName string,
) (containerInfo, error) {
	res, err := runner.Run(ctx, CommandSpec{
		Name:    "podman",
		Args:    []string{"container", "inspect", "--format", "json", containerName},
		Env:     podmanEnv(env),
		Timeout: podmanInspectTimeout,
	})
	if err != nil {
		return containerInfo{}, commandError(redactor, "podman container inspect "+containerName, res, err)
	}
	var entries []containerInspectEntry
	if err := json.Unmarshal(res.Stdout, &entries); err != nil {
		return containerInfo{}, fmt.Errorf("parse podman container inspect for %s: %w", containerName, err)
	}
	if len(entries) != 1 {
		return containerInfo{}, fmt.Errorf("podman container inspect for %s returned %d entries, expected 1", containerName, len(entries))
	}

	entry := entries[0]
	pairs := make([]envPair, 0, len(entry.Config.Env))
	envMap := make(map[string]string, len(entry.Config.Env))
	for _, raw := range entry.Config.Env {
		key, val, ok := strings.Cut(raw, "=")
		if !ok || !envKeyPattern.MatchString(key) {
			continue
		}
		if isSensitiveEnvKey(key) {
			redactor.Add(val)
		}
		envMap[key] = val
		if skipForwardedEnvKey(key) {
			continue
		}
		pairs = append(pairs, envPair{Key: key, Value: val})
	}

	info := containerInfo{
		ID:      strings.TrimSpace(entry.ID),
		ImageID: strings.TrimSpace(entry.Image),
		Env:     pairs,
		Mounts:  entry.Mounts,
	}

	authToken, err := loadContainerAuthToken(envMap, entry.Mounts, redactor)
	if err != nil {
		return info, err
	}
	info.AuthToken = authToken
	return info, nil
}

func skipForwardedEnvKey(key string) bool {
	switch key {
	case "HOSTNAME", "HOME", "PATH", "TERM", "container", "PWD", "SHLVL", "_":
		return true
	default:
		return false
	}
}

func loadContainerAuthToken(envMap map[string]string, mounts []containerMount, redactor *Redactor) (string, error) {
	if token := strings.TrimSpace(envMap["VIKUNJA_MCP_AUTH_TOKEN"]); token != "" {
		redactor.Add(token)
		return token, nil
	}
	containerPath := strings.TrimSpace(envMap["VIKUNJA_MCP_AUTH_TOKEN_FILE"])
	if containerPath == "" {
		return "", nil
	}
	hostPath, ok := resolveBindSource(containerPath, mounts)
	if !ok {
		return "", fmt.Errorf("%w: VIKUNJA_MCP_AUTH_TOKEN_FILE is not backed by a bind mount on the running container", errAuthToken)
	}
	token, err := readTokenFile(hostPath)
	if err != nil {
		return "", fmt.Errorf("%w: VIKUNJA_MCP_AUTH_TOKEN_FILE: %w", errAuthToken, err)
	}
	redactor.Add(token)
	return token, nil
}

func resolveBindSource(containerPath string, mounts []containerMount) (string, bool) {
	if !path.IsAbs(containerPath) {
		return "", false
	}
	cleanTarget := path.Clean(containerPath)
	bestLen := -1
	bestHost := ""
	for _, m := range mounts {
		if m.Type != "bind" || !path.IsAbs(m.Destination) {
			continue
		}
		dst := path.Clean(m.Destination)
		if dst == cleanTarget && len(dst) > bestLen {
			bestLen = len(dst)
			bestHost = m.Source
			continue
		}
		prefix := dst
		if !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
		if strings.HasPrefix(cleanTarget, prefix) && len(dst) > bestLen {
			rel := strings.TrimPrefix(cleanTarget, prefix)
			bestLen = len(dst)
			bestHost = filepath.Join(m.Source, filepath.FromSlash(rel))
		}
	}
	return bestHost, bestLen >= 0
}

func pullImage(
	ctx context.Context,
	runner CommandRunner,
	env func(string) (string, bool),
	redactor *Redactor,
	digest string,
) error {
	ref := ImageRepository + "@" + digest
	res, err := runner.Run(ctx, CommandSpec{
		Name:    "podman",
		Args:    []string{"pull", ref},
		Env:     podmanEnv(env),
		Timeout: podmanPullTimeout,
	})
	if err != nil {
		return commandError(redactor, "podman pull "+ref, res, err)
	}
	return nil
}

func tagImage(
	ctx context.Context,
	runner CommandRunner,
	env func(string) (string, bool),
	redactor *Redactor,
	sourceRef, targetRef string,
) error {
	if !imageIDPattern.MatchString(sourceRef) {
		return fmt.Errorf("invalid source image reference %q", sourceRef)
	}
	res, err := runner.Run(ctx, CommandSpec{
		Name:    "podman",
		Args:    []string{"tag", sourceRef, targetRef},
		Env:     podmanEnv(env),
		Timeout: podmanTagTimeout,
	})
	if err != nil {
		return commandError(redactor, "podman tag "+targetRef, res, err)
	}
	return nil
}

// checkCandidateConfig runs `check-config` inside candidateID with the active
// container's mounts and environment (written to a 0600 temp --env-file so
// secrets never enter argv or host podman env). No network is attached and the
// root filesystem stays read-only with all capabilities dropped.
func checkCandidateConfig(
	ctx context.Context,
	runner CommandRunner,
	env func(string) (string, bool),
	redactor *Redactor,
	candidateID string,
	ci containerInfo,
) (retErr error) {
	if !imageIDPattern.MatchString(candidateID) {
		return fmt.Errorf("invalid candidate image ID %q", candidateID)
	}

	args := []string{
		"run", "--rm",
		"--network", "none",
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges:true",
	}
	for _, m := range ci.Mounts {
		if m.Type != "bind" {
			return fmt.Errorf("unsupported mount type %q on running container: only bind mounts can be checked safely", m.Type)
		}
		if err := validateBindPath(m.Source, false); err != nil {
			return fmt.Errorf("invalid mount source path: %w", err)
		}
		if err := validateBindPath(m.Destination, true); err != nil {
			return fmt.Errorf("invalid mount destination path: %w", err)
		}
		args = append(args, "-v", m.Source+":"+m.Destination+":ro")
	}

	var envFilePath string
	if len(ci.Env) > 0 {
		dir, err := os.MkdirTemp("", "vikunja-updater-env-*")
		if err != nil {
			return fmt.Errorf("create temp dir for check-config env file: %w", err)
		}
		defer func() {
			if rmErr := os.RemoveAll(dir); rmErr != nil && retErr == nil {
				retErr = fmt.Errorf("remove temp dir for check-config env file: %w", rmErr)
			}
		}()
		envFilePath = filepath.Join(dir, "container.env")
		if err := writeEnvFile(envFilePath, ci.Env); err != nil {
			return err
		}
		args = append(args, "--env-file", envFilePath)
	}

	args = append(args, candidateID, "check-config")
	res, err := runner.Run(ctx, CommandSpec{
		Name:    "podman",
		Args:    args,
		Env:     podmanEnv(env),
		Timeout: podmanCheckTimeout,
	})
	if err != nil {
		return commandError(redactor, "candidate check-config", res, err)
	}
	return nil
}

func validateBindPath(p string, containerPath bool) error {
	if p == "" || strings.HasPrefix(p, "-") || strings.ContainsAny(p, "\r\n\x00") {
		return errors.New("path is empty, starts with '-', or contains NUL or newline")
	}
	if containerPath {
		if !path.IsAbs(p) {
			return errors.New("container mount path must be absolute")
		}
		if strings.Contains(p, ":") {
			return errors.New("container mount path must not contain ':'")
		}
		return nil
	}
	if !filepath.IsAbs(p) {
		return errors.New("host mount path must be absolute")
	}
	vol := filepath.VolumeName(p)
	rest := p
	if len(vol) == 2 && vol[1] == ':' &&
		((vol[0] >= 'A' && vol[0] <= 'Z') || (vol[0] >= 'a' && vol[0] <= 'z')) {
		rest = p[2:]
	}
	if strings.Contains(rest, ":") {
		return errors.New("host mount path must not contain ':'")
	}
	return nil
}

func writeEnvFile(path string, pairs []envPair) (retErr error) {
	// Deduplicate keeping the last value per key so output is deterministic.
	index := make(map[string]int, len(pairs))
	dedup := make([]envPair, 0, len(pairs))
	for _, p := range pairs {
		if !envKeyPattern.MatchString(p.Key) {
			return fmt.Errorf("invalid environment variable name %q", p.Key)
		}
		if strings.ContainsAny(p.Value, "\r\n\x00") {
			return fmt.Errorf("environment variable %s contains CR, LF, or NUL", p.Key)
		}
		if pos, ok := index[p.Key]; ok {
			dedup[pos] = p
			continue
		}
		index[p.Key] = len(dedup)
		dedup = append(dedup, p)
	}
	slices.SortFunc(dedup, func(a, b envPair) int {
		return strings.Compare(a.Key, b.Key)
	})

	var buf bytes.Buffer
	for _, p := range dedup {
		buf.WriteString(p.Key)
		buf.WriteByte('=')
		buf.WriteString(p.Value)
		buf.WriteByte('\n')
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create check-config env file: %w", err)
	}
	if _, err := file.Write(buf.Bytes()); err != nil {
		return errors.Join(fmt.Errorf("write check-config env file: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close check-config env file: %w", err)
	}
	return nil
}
