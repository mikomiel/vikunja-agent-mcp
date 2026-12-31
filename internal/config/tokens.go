package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
)

const maxTokenFileBytes = 4096

// readToken reads the token of a file. It reads once and asks for no size, so a pipe works. An
// error says neither the path nor the content: a token that was put where the path belongs must not
// reach a log. The caller adds the name of the setting.
func readToken(path string) (string, error) {
	content, err := readLimited(path, maxTokenFileBytes+1)
	if failed, ok := errors.AsType[*fs.PathError](err); ok {
		err = failed.Err // Without the path.
	}
	if err != nil {
		return "", fmt.Errorf("cannot read the file: %w", err)
	}
	if len(content) > maxTokenFileBytes {
		return "", fmt.Errorf("the file is larger than %d bytes, so it holds no token", maxTokenFileBytes)
	}
	text, err := values.FileText(content)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(text)
	if token == "" {
		return "", errors.New("the file is empty")
	}
	return token, nil
}

func readLimited(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(io.LimitReader(file, limit))
	return content, errors.Join(err, file.Close())
}

// tokenFile returns the path that fileVariable names in place of variable. Both together stop the
// start: nobody could tell which token is in use.
func tokenFile(getenv func(string) string, variable, fileVariable string) (string, error) {
	path := strings.TrimSpace(getenv(fileVariable))
	if path != "" && strings.TrimSpace(getenv(variable)) != "" {
		return "", fmt.Errorf("%s and %s are both set: keep one of them", variable, fileVariable)
	}
	return path, nil
}
