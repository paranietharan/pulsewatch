package contracts

import (
	"log/slog"
	"os"
	"strings"
)

// NewLogger creates a structured JSON logger and a LevelVar configured to levelStr.
func NewLogger(levelStr string) (*slog.Logger, *slog.LevelVar) {
	lvl := &slog.LevelVar{}
	SetLogLevel(lvl, levelStr)
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: lvl,
	}))
	return logger, lvl
}

// SetLogLevel updates a slog.LevelVar from a string ("debug", "info", "warn", "error").
func SetLogLevel(lvl *slog.LevelVar, levelStr string) {
	if lvl == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "debug":
		lvl.Set(slog.LevelDebug)
	case "warn", "warning":
		lvl.Set(slog.LevelWarn)
	case "error":
		lvl.Set(slog.LevelError)
	default:
		lvl.Set(slog.LevelInfo)
	}
}
