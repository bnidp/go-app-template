package main

import (
	"context"
	"io"
	"log/slog"
)

// newLogger writes JSON lines with `timestamp`, `level` and `message`, as apps in every language do.
func newLogger(out io.Writer, level slog.Level) *slog.Logger {
	names := map[string]string{slog.TimeKey: "timestamp", slog.MessageKey: "message"}
	return slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, attr slog.Attr) slog.Attr {
			if name, ok := names[attr.Key]; ok && len(groups) == 0 {
				attr.Key = name
			}
			return attr
		},
	}))
}

type loggerKey struct{}

func withLogger(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, logger)
}

// loggerFrom returns the logger of the request: its lines have the request's ID.
func loggerFrom(ctx context.Context) *slog.Logger {
	if logger, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return logger
	}
	return slog.Default()
}
