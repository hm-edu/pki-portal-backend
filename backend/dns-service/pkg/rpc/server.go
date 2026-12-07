package rpc

import (
	"connectrpc.com/connect/v2"
	"github.com/hm-edu/dns-service/pkg/core"
	"github.com/hm-edu/portal-common/portalapisconnect"
	commonRpc "github.com/hm-edu/portal-common/rpc"

	"go.uber.org/zap"
)

// Config is the basic structure of the RPC configuration
type Config = commonRpc.Config

// NewServer creates a new server providing the DNS service.
func NewServer(config *Config, logger *zap.Logger, provider core.DNSProvider) *commonRpc.Server {
	return commonRpc.NewServer(config, logger, func(server *connect.Server) {
		portalapisconnect.RegisterDNSServiceHandler(server, NewDNSServer(logger, provider))
	})
}
