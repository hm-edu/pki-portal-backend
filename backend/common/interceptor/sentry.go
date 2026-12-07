// Package interceptor provides Connect (https://connectrpc.com) interceptors
// that report errors and panics to Sentry, propagate distributed traces via
// the request headers, and start Sentry transactions/spans for every RPC call.
package interceptor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/getsentry/sentry-go"
)

// Option configures the Sentry interceptor behaviour.
type Option interface {
	apply(*options)
}

type options struct {
	repanic         bool
	waitForDelivery bool
	timeout         time.Duration
	reportOn        func(error) bool
}

var defaultOptions = options{
	repanic:         false,
	waitForDelivery: false,
	timeout:         2 * time.Second,
	reportOn:        func(error) bool { return true },
}

func buildOptions(opts []Option) options {
	o := defaultOptions
	for _, opt := range opts {
		opt.apply(&o)
	}
	return o
}

type repanicOption bool

func (r repanicOption) apply(o *options) { o.repanic = bool(r) }

// WithRepanic configures whether the interceptor should re-panic after
// recovering and reporting a panic to Sentry.
func WithRepanic(b bool) Option { return repanicOption(b) }

type waitForDeliveryOption bool

func (w waitForDeliveryOption) apply(o *options) { o.waitForDelivery = bool(w) }

// WithWaitForDelivery blocks the RPC response until Sentry has delivered the
// event (up to the configured timeout).
func WithWaitForDelivery(b bool) Option { return waitForDeliveryOption(b) }

type timeoutOption time.Duration

func (t timeoutOption) apply(o *options) { o.timeout = time.Duration(t) }

// WithTimeout sets the maximum time to wait for Sentry event delivery.
func WithTimeout(t time.Duration) Option { return timeoutOption(t) }

type reportOnOption func(error) bool

func (r reportOnOption) apply(o *options) { o.reportOn = r }

// WithReportOn overrides the predicate used to decide whether an error should
// be reported to Sentry. Defaults to always reporting.
func WithReportOn(f func(error) bool) Option { return reportOnOption(f) }

// ReportOnCodes returns a predicate that only reports errors whose Connect
// code is in cc.
func ReportOnCodes(cc ...connect.Code) func(error) bool {
	return func(err error) bool {
		return err != nil && slices.Contains(cc, connect.CodeOf(err))
	}
}

// SentryServer returns an interceptor for servers. It clones a Sentry hub per
// call, starts a transaction continuing any distributed trace present in the
// request headers and captures panics and errors.
func SentryServer(opts ...Option) connect.ServerInterceptor {
	o := buildOptions(opts)
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) (err error) {
			hub, ctx := hubFromContext(ctx)
			var header *connect.Header
			if info, ok := connect.CallInfoForServerContext(ctx); ok {
				header = info.RequestHeader()
			}
			tx := startServerTransaction(ctx, spec.Procedure, header)
			ctx = tx.Context()
			defer tx.Finish()
			defer o.recover(ctx, hub, tx, &err)

			err = next(ctx, spec, stream)
			o.finish(hub, tx, err)
			return err
		}
	}
}

// SentryClient returns an interceptor for clients. It starts a child span
// covering the whole call and propagates the trace to the remote service via
// the request headers.
func SentryClient(opts ...Option) connect.ClientInterceptor {
	o := buildOptions(opts)
	return func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			hub, ctx := hubFromContext(ctx)
			span := sentry.StartSpan(ctx, "rpc.client", sentry.WithDescription(spec.Procedure))
			span.SetData("rpc.method", spec.Procedure)
			// The headers are sent with the first message, so they can still
			// be modified here.
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set(sentry.SentryTraceHeader, span.ToSentryTrace())
				info.RequestHeader().Set(sentry.SentryBaggageHeader, span.ToBaggage())
			}
			done := func(err error) {
				o.finish(hub, span, err)
				span.Finish()
			}

			stream, err := next(span.Context(), spec)
			if err != nil {
				done(err)
				return nil, err
			}
			return &clientStream{ClientStream: stream, done: done}, nil
		}
	}
}

// clientStream reports the end of a call. A call ends as soon as Receive
// fails (which includes the regular end of the response stream) or the stream
// is closed, whatever happens first.
type clientStream struct {
	connect.ClientStream
	once sync.Once
	done func(error)
}

func (s *clientStream) Receive(msg any) error {
	err := s.ClientStream.Receive(msg)
	if err != nil {
		s.once.Do(func() {
			if errors.Is(err, io.EOF) {
				s.done(nil)
				return
			}
			s.done(err)
		})
	}
	return err
}

func (s *clientStream) Close() error {
	err := s.ClientStream.Close()
	s.once.Do(func() { s.done(err) })
	return err
}

// finish reports the error (if any) and stores the resulting status on the
// span.
func (o options) finish(hub *sentry.Hub, span *sentry.Span, err error) {
	if err != nil && o.reportOn(err) {
		hub.CaptureException(err)
		if span.IsTransaction() {
			span.Sampled = sentry.SampledTrue
		}
	}
	span.Status = toSpanStatus(err)
}

// recover reports a panic to Sentry. Unless re-panicking is requested the
// panic is turned into an internal error, so the caller gets a proper
// response.
func (o options) recover(ctx context.Context, hub *sentry.Hub, tx *sentry.Span, err *error) {
	r := recover()
	if r == nil {
		return
	}
	hub.RecoverWithContext(ctx, r)
	if o.waitForDelivery {
		hub.Flush(o.timeout)
	}
	if o.repanic {
		panic(r)
	}
	tx.Status = sentry.SpanStatusInternalError
	*err = connect.NewError(connect.CodeInternal, "internal error").WithCause(fmt.Errorf("panic: %v", r))
}

// hubFromContext returns a per-request hub, creating one if necessary.
func hubFromContext(ctx context.Context) (*sentry.Hub, context.Context) {
	hub := sentry.GetHubFromContext(ctx)
	if hub == nil {
		hub = sentry.CurrentHub().Clone()
		ctx = sentry.SetHubOnContext(ctx, hub)
	}
	return hub, ctx
}

// startServerTransaction starts the transaction for an incoming call. If the
// request headers carry a Sentry trace, the trace is continued.
func startServerTransaction(ctx context.Context, procedure string, header *connect.Header) *sentry.Span {
	opts := []sentry.SpanOption{
		sentry.WithOpName("rpc.server"),
		sentry.WithDescription(procedure),
		sentry.WithTransactionSource(sentry.SourceURL),
	}
	// ContinueFromHeaders must not be used without a trace header; otherwise
	// every call would be treated as the continuation of an empty trace.
	if header != nil {
		if trace := header.Get(sentry.SentryTraceHeader); trace != "" {
			opts = append(opts, sentry.ContinueFromHeaders(trace, header.Get(sentry.SentryBaggageHeader)))
		}
	}
	tx := sentry.StartTransaction(ctx, procedure, opts...)
	tx.SetData("rpc.method", procedure)
	return tx
}

func toSpanStatus(err error) sentry.SpanStatus {
	if err == nil {
		return sentry.SpanStatusOK
	}
	switch connect.CodeOf(err) {
	case connect.CodeCanceled:
		return sentry.SpanStatusCanceled
	case connect.CodeUnknown:
		return sentry.SpanStatusUnknown
	case connect.CodeInvalidArgument:
		return sentry.SpanStatusInvalidArgument
	case connect.CodeDeadlineExceeded:
		return sentry.SpanStatusDeadlineExceeded
	case connect.CodeNotFound:
		return sentry.SpanStatusNotFound
	case connect.CodeAlreadyExists:
		return sentry.SpanStatusAlreadyExists
	case connect.CodePermissionDenied:
		return sentry.SpanStatusPermissionDenied
	case connect.CodeResourceExhausted:
		return sentry.SpanStatusResourceExhausted
	case connect.CodeFailedPrecondition:
		return sentry.SpanStatusFailedPrecondition
	case connect.CodeAborted:
		return sentry.SpanStatusAborted
	case connect.CodeOutOfRange:
		return sentry.SpanStatusOutOfRange
	case connect.CodeUnimplemented:
		return sentry.SpanStatusUnimplemented
	case connect.CodeInternal:
		return sentry.SpanStatusInternalError
	case connect.CodeUnavailable:
		return sentry.SpanStatusUnavailable
	case connect.CodeDataLoss:
		return sentry.SpanStatusDataLoss
	case connect.CodeUnauthenticated:
		return sentry.SpanStatusUnauthenticated
	default:
		return sentry.SpanStatusUndefined
	}
}
