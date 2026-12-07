package rpc

import (
	"connectrpc.com/connect/v2"

	"github.com/hm-edu/portal-common/interceptor"
	"github.com/hm-edu/portal-common/portalapisconnect"
	commonRpc "github.com/hm-edu/portal-common/rpc"

	"go.uber.org/zap"
)

// Config is the basic structure of the RPC configuration
type Config struct {
	commonRpc.Config `mapstructure:",squash"`
	DomainService    string `mapstructure:"domain_service"`
}

// NewServer creates a new server providing the EAB service.
func NewServer(config *Config, logger *zap.Logger, provisionerID string) *commonRpc.Server {
	domainClient := portalapisconnect.NewDomainServiceClient(
		commonRpc.NewClient(config.DomainService, interceptor.SentryClient()),
	)

	// Only the service itself reports its warnings and errors to Sentry; the
	// outcome of the calls is already reported by the interceptors.
	api := newEabAPIServer(domainClient, commonRpc.InitSentry(logger, config.SentryDSN), provisionerID)
	return commonRpc.NewServer(&config.Config, logger, func(server *connect.Server) {
		portalapisconnect.RegisterEABServiceHandler(server, api)
	})
}
