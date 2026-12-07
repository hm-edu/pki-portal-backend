// Package api provides the public API of the PKI service.
package api

import (
	"connectrpc.com/connect/v2"

	"github.com/hm-edu/pki-rest-interface/pkg/api/smime"
	"github.com/hm-edu/pki-rest-interface/pkg/api/ssl"
	"github.com/hm-edu/pki-rest-interface/pkg/cfg"
	"github.com/hm-edu/portal-common/api"
	"github.com/hm-edu/portal-common/gen/portal/v1/portalv1connect"
	"github.com/hm-edu/portal-common/portalapisconnect"
	"github.com/hm-edu/portal-common/rpc"

	"go.uber.org/zap"
)

// NewServer creates the server providing the public API.
func NewServer(logger *zap.Logger, config *api.Config, handlerCfg *cfg.HandlerConfiguration) *rpc.Server {
	clientInterceptors := rpc.SentryClientInterceptors(config.SentryDSN)
	domainClient := portalapisconnect.NewDomainServiceClient(rpc.NewClient(handlerCfg.DomainService, clientInterceptors...))
	sslClient := portalapisconnect.NewSSLServiceClient(rpc.NewClient(handlerCfg.SslService, clientInterceptors...))
	smimeClient := portalapisconnect.NewSmimeServiceClient(rpc.NewClient(handlerCfg.SmimeService, clientInterceptors...))

	scopes := map[string]string{
		portalv1connect.SslServiceName:   "Certificates",
		portalv1connect.SmimeServiceName: "Certificates",
	}
	return rpc.NewPublicServer(config, logger, scopes, nil, func(server *connect.Server) {
		portalv1connect.RegisterSslServiceHandler(server, ssl.NewHandler(domainClient, sslClient))
		portalv1connect.RegisterSmimeServiceHandler(server, smime.NewHandler(smimeClient, handlerCfg.RejectStudents))
	})
}
