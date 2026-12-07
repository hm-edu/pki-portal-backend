package rpc

import (
	"connectrpc.com/connect/v2"

	"github.com/hm-edu/domain-rest-interface/pkg/store"
	"github.com/hm-edu/portal-common/portalapisconnect"
	commonRpc "github.com/hm-edu/portal-common/rpc"

	"go.uber.org/zap"
)

// Config is the basic structure of the RPC configuration
type Config = commonRpc.Config

// NewServer creates a new server providing the domain service.
func NewServer(config *Config, logger *zap.Logger, store *store.DomainStore, admins []string) *commonRpc.Server {
	// Only the service itself reports its warnings and errors to Sentry; the
	// outcome of the calls is already reported by the interceptors.
	api := newDomainAPIServer(store, commonRpc.InitSentry(logger, config.SentryDSN), admins)
	return commonRpc.NewServer(config, logger, func(server *connect.Server) {
		portalapisconnect.RegisterDomainServiceHandler(server, api)
	})
}
