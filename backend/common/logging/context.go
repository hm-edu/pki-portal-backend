package logging

import (
	"context"

	"go.uber.org/zap"
)

// NewContext returns a context carrying the given logger.
func NewContext(ctx context.Context, logger *zap.Logger) context.Context {
	return context.WithValue(ctx, LoggingContextKey, logger)
}

// FromContext returns the logger of the current call. It falls back to the
// global logger if the context carries none.
func FromContext(ctx context.Context) *zap.Logger {
	if logger, ok := ctx.Value(LoggingContextKey).(*zap.Logger); ok {
		return logger
	}
	return zap.L()
}
