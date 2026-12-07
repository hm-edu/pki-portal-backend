package interceptor

import (
	"context"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/hm-edu/portal-common/logging"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// LoggingServer returns an interceptor for servers that writes one log entry
// for every call. The handlers get a logger carrying the details of the call
// using logging.FromContext.
func LoggingServer(logger *zap.Logger) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			start := time.Now()
			callLogger := logger.With(zap.String("rpc.procedure", spec.Procedure))
			info, hasInfo := connect.CallInfoForServerContext(ctx)
			if hasInfo {
				callLogger = callLogger.With(zap.String("peer.address", info.PeerAddr))
				if id := info.RequestHeader().Get("X-Request-Id"); id != "" {
					callLogger = callLogger.With(zap.String("request_id", id))
				}
			}
			err := next(logging.NewContext(ctx, callLogger), spec, stream)

			code := "ok"
			if err != nil {
				code = connect.CodeOf(err).String()
			}
			fields := []zap.Field{
				zap.String("rpc.code", code),
				zap.Duration("rpc.duration", time.Since(start)),
				zap.Error(err),
			}
			if hasInfo {
				fields = append(fields, zap.String("rpc.protocol", info.Protocol))
			}
			callLogger.Check(levelOf(err), "finished call").Write(fields...)
			return err
		}
	}
}

// levelOf maps the result of a call to a log level: errors caused by the
// caller are logged as warnings, errors caused by the service as errors.
func levelOf(err error) zapcore.Level {
	if err == nil {
		return zapcore.InfoLevel
	}
	switch connect.CodeOf(err) {
	case connect.CodeUnknown, connect.CodeDeadlineExceeded, connect.CodeUnimplemented,
		connect.CodeInternal, connect.CodeUnavailable, connect.CodeDataLoss:
		return zapcore.ErrorLevel
	default:
		return zapcore.WarnLevel
	}
}
