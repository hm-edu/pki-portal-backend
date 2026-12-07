package rpc

import (
	"context"
	"net"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-common/portalapisconnect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type grpcDNSServer struct {
	pb.UnimplementedDNSServiceServer
}

func (grpcDNSServer) List(_ context.Context, req *pb.ListRequest) (*pb.ListResponse, error) {
	if req.GetZone() == "" {
		return nil, status.Error(codes.InvalidArgument, "zone required")
	}
	return &pb.ListResponse{Records: []*pb.DNSRecord{{Name: req.GetZone()}}}, nil
}

// TestClientAgainstGRPCServer ensures the clients are able to call services
// that are still served by grpc-go.
func TestClientAgainstGRPCServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer()
	pb.RegisterDNSServiceServer(srv, grpcDNSServer{})
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(srv.Stop)

	client := portalapisconnect.NewDNSServiceClient(NewClient(listener.Addr().String()))

	resp, err := client.List(t.Context(), &pb.ListRequest{Zone: "example.edu."})
	require.NoError(t, err)
	assert.Equal(t, "example.edu.", resp.GetRecords()[0].GetName())

	_, err = client.List(t.Context(), &pb.ListRequest{})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = client.Add(t.Context(), &pb.AddRequest{})
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
}

// TestClientMessageSize ensures the clients accept responses of any size, as
// e.g. the list of all certificates exceeds the default limit of 4 MiB, while
// the servers still refuse overly large requests.
func TestClientMessageSize(t *testing.T) {
	client := portalapisconnect.NewDNSServiceClient(NewClient(serve(t)))

	resp, err := client.List(t.Context(), &pb.ListRequest{Zone: largeZone})
	require.NoError(t, err)
	assert.Len(t, resp.GetRecords()[0].GetName(), largeSize)

	_, err = client.List(t.Context(), &pb.ListRequest{Zone: strings.Repeat("a", largeSize)})
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
}
