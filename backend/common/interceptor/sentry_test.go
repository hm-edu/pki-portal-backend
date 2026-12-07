package interceptor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/getsentry/sentry-go"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-common/portalapisconnect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"
)

// transport collects the events instead of sending them to Sentry.
type transport struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (t *transport) Configure(sentry.ClientOptions) {}
func (t *transport) SendEvent(event *sentry.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.events = append(t.events, event)
}
func (t *transport) Flush(time.Duration) bool              { return true }
func (t *transport) FlushWithContext(context.Context) bool { return true }
func (t *transport) Close()                                {}

// exceptions returns everything that was reported, transactions excluded.
func (t *transport) exceptions() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var values []string
	for _, event := range t.events {
		if event.Message != "" {
			// Recovered panics that are no errors are reported as message.
			values = append(values, event.Message)
		}
		for _, exception := range event.Exception {
			values = append(values, exception.Value)
		}
	}
	return values
}

type dnsServer struct {
	portalapisconnect.UnimplementedDNSServiceHandler
	traceID string
}

func (s *dnsServer) List(ctx context.Context, _ *pb.ListRequest) (*pb.ListResponse, error) {
	s.traceID = sentry.SpanFromContext(ctx).TraceID.String()
	return &pb.ListResponse{}, nil
}

func (s *dnsServer) Add(context.Context, *pb.AddRequest) (*emptypb.Empty, error) {
	return nil, connect.NewError(connect.CodeNotFound, "no such zone")
}

func (s *dnsServer) Delete(context.Context, *pb.DeleteRequest) (*emptypb.Empty, error) {
	panic("boom")
}

func setup(t *testing.T, opts ...Option) (*transport, *dnsServer, portalapisconnect.DNSServiceClient) {
	t.Helper()
	tr := &transport{}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:              "https://key@sentry.invalid/1",
		Transport:        tr,
		EnableTracing:    true,
		TracesSampleRate: 1.0,
	})
	require.NoError(t, err)
	sentry.CurrentHub().BindClient(client)
	t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })

	impl := &dnsServer{}
	srv := serve(t, impl, opts...)
	rpcClient := connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL), SentryClient(opts...))
	return tr, impl, portalapisconnect.NewDNSServiceClient(rpcClient)
}

// serve starts a server providing the DNS service instrumented with the
// Sentry interceptor.
func serve(t *testing.T, impl *dnsServer, opts ...Option) *httptest.Server {
	t.Helper()
	server := connect.NewServer(SentryServer(opts...))
	portalapisconnect.RegisterDNSServiceHandler(server, impl)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// plainClient returns a client that is not instrumented, so it neither sends
// trace headers nor reports anything.
func plainClient(srv *httptest.Server) portalapisconnect.DNSServiceClient {
	return portalapisconnect.NewDNSServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
}

func TestSentryPropagatesTrace(t *testing.T) {
	_, impl, client := setup(t)

	tx := sentry.StartTransaction(t.Context(), "test")
	_, err := client.List(tx.Context(), &pb.ListRequest{})
	tx.Finish()

	require.NoError(t, err)
	assert.Equal(t, tx.TraceID.String(), impl.traceID)
}

func TestSentryWithoutIncomingTrace(t *testing.T) {
	_, impl, _ := setup(t)

	_, err := plainClient(serve(t, impl)).List(t.Context(), &pb.ListRequest{})
	require.NoError(t, err)
	assert.NotEmpty(t, impl.traceID)
}

func TestSentryReportsErrors(t *testing.T) {
	tr, _, client := setup(t)

	_, err := client.Add(t.Context(), &pb.AddRequest{})
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Contains(t, tr.exceptions(), "not_found: no such zone")
}

func TestSentryReportOnCodes(t *testing.T) {
	tr, _, client := setup(t, WithReportOn(ReportOnCodes(connect.CodeInternal)))

	_, err := client.Add(t.Context(), &pb.AddRequest{})
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Empty(t, tr.exceptions())
}

func TestSentryRecoversPanics(t *testing.T) {
	tr, impl, _ := setup(t)

	// Only the handler is instrumented, so the panic is the only report.
	_, err := plainClient(serve(t, impl)).Delete(t.Context(), &pb.DeleteRequest{})
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	require.Len(t, tr.exceptions(), 1)
	assert.Contains(t, tr.exceptions()[0], "boom")
}
