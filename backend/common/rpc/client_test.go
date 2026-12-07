package rpc

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-apis/portalapisconnect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
