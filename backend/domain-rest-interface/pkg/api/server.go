// Package api provides the public API of the domain service.
package api

import (
	"context"

	"connectrpc.com/connect/v2"

	"github.com/hm-edu/domain-rest-interface/pkg/api/domains"
	"github.com/hm-edu/domain-rest-interface/pkg/database"
	"github.com/hm-edu/domain-rest-interface/pkg/store"
	commonApi "github.com/hm-edu/portal-common/api"
	"github.com/hm-edu/portal-common/gen/portal/v1/portalv1connect"
	"github.com/hm-edu/portal-common/portalapisconnect"
	"github.com/hm-edu/portal-common/rpc"

	"go.uber.org/zap"
)

// NewServer creates the server providing the public API.
func NewServer(logger *zap.Logger, config *commonApi.Config, store *store.DomainStore, pkiService portalapisconnect.SSLServiceClient, admins []string) *rpc.Server {
	scopes := map[string]string{
		portalv1connect.DomainsServiceName: "Domains",
	}
	healthy := func(ctx context.Context) error {
		return database.DB.Internal.PingContext(ctx)
	}
	return rpc.NewPublicServer(config, logger, scopes, healthy, func(server *connect.Server) {
		portalv1connect.RegisterDomainsServiceHandler(server, domains.NewHandler(store, pkiService, admins))
	})
}
