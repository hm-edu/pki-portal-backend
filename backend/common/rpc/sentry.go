package rpc

import (
	"github.com/TheZeroSlave/zapsentry"
	"github.com/getsentry/sentry-go"
	"github.com/hm-edu/portal-common/interceptor"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"connectrpc.com/connect/v2"
	"connectrpc.com/grpchealth/v2"
)

// InitSentry binds a Sentry client for the given DSN to the current hub and
// returns a logger that additionally forwards warnings and errors to Sentry.
// If no DSN is configured or the initialization fails, the passed logger is
// returned unchanged.
func InitSentry(logger *zap.Logger, dsn string) *zap.Logger {
	if dsn == "" {
		return logger
	}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:                dsn,
		TracesSampleRate:   1.0,
		EnableTracing:      true,
		IgnoreTransactions: []string{"/" + grpchealth.HealthV1ServiceName + "/Check"},
	})
	if err != nil {
		logger.Warn("Sentry initialization failed", zap.Error(err))
		return logger
	}
	sentry.CurrentHub().BindClient(client)
	core, err := zapsentry.NewCore(zapsentry.Configuration{
		Level:             zapcore.WarnLevel,
		EnableBreadcrumbs: true,
		BreadcrumbLevel:   zapcore.InfoLevel,
	}, zapsentry.NewSentryClientFromClient(client))
	if err != nil {
		logger.Error("Sentry initialization failed", zap.Error(err))
		return logger
	}
	return zapsentry.AttachCoreToLogger(core, logger)
}

// SentryClientInterceptors returns the interceptors for clients: calls are
// only traced if Sentry is configured.
func SentryClientInterceptors(dsn string) []connect.ClientInterceptor {
	if dsn == "" {
		return nil
	}
	return []connect.ClientInterceptor{interceptor.SentryClient()}
}
