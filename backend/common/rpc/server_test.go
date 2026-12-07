package rpc

import (
	"context"
	"net"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/grpchealth/v2"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-apis/portalapisconnect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type dnsServer struct {
	portalapisconnect.UnimplementedDNSServiceHandler
}

// largeZone makes the test server respond with a message exceeding the default
// read limit of Connect (4 MiB).
const largeZone = "large."

const largeSize = 5 * 1024 * 1024

func (dnsServer) List(_ context.Context, req *pb.ListRequest) (*pb.ListResponse, error) {
	if req.GetZone() == largeZone {
		return &pb.ListResponse{Records: []*pb.DNSRecord{{Name: strings.Repeat("a", largeSize)}}}, nil
	}
	return &pb.ListResponse{Records: []*pb.DNSRecord{{Name: req.GetZone()}}}, nil
}

func (dnsServer) Add(context.Context, *pb.AddRequest) (*emptypb.Empty, error) {
	return nil, connect.NewError(connect.CodeInvalidArgument, "invalid record")
}

func (dnsServer) Delete(context.Context, *pb.DeleteRequest) (*emptypb.Empty, error) {
	panic("boom")
}

// serve starts a server providing the DNS service on a random port and
// returns its address.
func serve(t *testing.T, opts ...ServerOption) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := NewServer(&Config{ServiceName: "dns"}, zap.NewNop(), func(server *connect.Server) {
		portalapisconnect.RegisterDNSServiceHandler(server, dnsServer{})
	}, opts...)
	stopCh := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Serve(listener, stopCh)
	}()
	t.Cleanup(func() {
		close(stopCh)
		<-done
	})
	return listener.Addr().String()
}

func TestServerProtocols(t *testing.T) {
	addr := serve(t)

	transport := func(opts ...connecthttp.Option) *connect.Client {
		return connect.NewClient(connecthttp.NewTransport(NewHTTPClient(), BaseURL(addr), opts...))
	}
	clients := map[string]*connect.Client{
		"default":  NewClient(addr),
		"connect":  transport(),
		"json":     transport(connecthttp.WithProtoJSON()),
		"grpc":     transport(connecthttp.WithGRPC()),
		"grpc-web": transport(connecthttp.WithGRPCWeb()),
	}
	for name, connectClient := range clients {
		t.Run(name, func(t *testing.T) {
			client := portalapisconnect.NewDNSServiceClient(connectClient)

			resp, err := client.List(t.Context(), &pb.ListRequest{Zone: "example.edu."})
			require.NoError(t, err)
			assert.Equal(t, "example.edu.", resp.GetRecords()[0].GetName())

			_, err = client.Add(t.Context(), &pb.AddRequest{})
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

			// Not implemented by the service.
			_, err = client.Update(t.Context(), &pb.UpdateRequest{})
			assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))

			// Panics must not tear down the server.
			_, err = client.Delete(t.Context(), &pb.DeleteRequest{})
			assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
		})
	}
}

// checkHealth calls the health check using grpc-go, like grpc_health_probe and
// the kubernetes probes do. Thereby it also ensures that services which still
// use grpc-go clients are able to call the server.
func checkHealth(t *testing.T, addr string, service string) (grpc_health_v1.HealthCheckResponse_ServingStatus, error) {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	resp, err := grpc_health_v1.NewHealthClient(conn).Check(t.Context(), &grpc_health_v1.HealthCheckRequest{Service: service})
	return resp.GetStatus(), err
}

func TestServerHealth(t *testing.T) {
	addr := serve(t)

	for _, service := range []string{"", "dns", portalapisconnect.DNSServiceName} {
		status, err := checkHealth(t, addr, service)
		require.NoError(t, err, service)
		assert.Equal(t, grpc_health_v1.HealthCheckResponse_SERVING, status, service)
	}

	_, err := checkHealth(t, addr, "unknown")
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// TestServerGRPCClient ensures services that still use grpc-go clients (like
// older releases of the ACME service) are able to call the server.
func TestServerGRPCClient(t *testing.T) {
	addr := serve(t)
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	resp := &pb.ListResponse{}
	err = conn.Invoke(t.Context(), portalapisconnect.DNSServiceListProcedure, &pb.ListRequest{Zone: "example.edu."}, resp)
	require.NoError(t, err)
	assert.Equal(t, "example.edu.", resp.GetRecords()[0].GetName())

	err = conn.Invoke(t.Context(), portalapisconnect.DNSServiceAddProcedure, &pb.AddRequest{}, &emptypb.Empty{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Equal(t, "invalid record", status.Convert(err).Message())
}

type failingChecker struct{}

func (failingChecker) Check(context.Context, *grpchealth.CheckRequest) (*grpchealth.CheckResponse, error) {
	return nil, connect.NewError(connect.CodeUnavailable, "database is down")
}

func TestServerCustomHealthChecker(t *testing.T) {
	addr := serve(t, WithHealthChecker(failingChecker{}))

	_, err := checkHealth(t, addr, "")
	assert.Equal(t, codes.Unavailable, status.Code(err))
}

func TestBaseURL(t *testing.T) {
	assert.Equal(t, "http://pki-service:8081", BaseURL("pki-service:8081"))
	assert.Equal(t, "http://pki-service:8081", BaseURL("http://pki-service:8081/"))
	assert.Equal(t, "https://pki.example.edu", BaseURL("https://pki.example.edu"))
}
