package tools

import (
	"log/slog"
	"strconv"
	"strings"

	"github.com/mikomiel/vikunja-agent-mcp/internal/board"
	"github.com/mikomiel/vikunja-agent-mcp/internal/vikunja"
)

// levels says for the code of a result who has to act. docs/configuration.md shows it to whoever
// runs the server. The codes of an HTTP status are in Level.
var levels = map[string]slog.Level{
	// Nothing failed, or the caller can often correct it.
	"ok":               slog.LevelInfo,
	"invalid_argument": slog.LevelInfo,
	board.NotFound:     slog.LevelInfo,
	board.Ambiguous:    slog.LevelInfo,
	board.Refused:      slog.LevelInfo,
	board.Conflict:     slog.LevelInfo,
	board.OutOfScope:   slog.LevelInfo,
	// Vikunja did not answer in a usable way.
	string(vikunja.Network):    slog.LevelWarn,
	string(vikunja.Timeout):    slog.LevelWarn,
	"http_429":                 slog.LevelWarn,
	string(vikunja.Redirect):   slog.LevelWarn,
	string(vikunja.Unreadable): slog.LevelWarn,
	string(vikunja.Incomplete): slog.LevelWarn,
	string(vikunja.TooLarge):   slog.LevelWarn,
	// Whoever runs the server has to act.
	string(vikunja.NoToken): slog.LevelError,
	board.Misconfigured:     slog.LevelError,
	"http_401":              slog.LevelError,
	"internal":              slog.LevelError,
}

// Level is the log level of a result with this code. A code that nobody has sorted is an error, so
// that no alert misses it.
func Level(code string) slog.Level {
	if level, known := levels[code]; known {
		return level
	}
	if text, found := strings.CutPrefix(code, "http_"); found {
		switch status, _ := strconv.Atoi(text); status / 100 {
		case 4:
			return slog.LevelInfo
		case 5:
			return slog.LevelWarn
		}
	}
	return slog.LevelError
}
