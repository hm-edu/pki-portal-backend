// Package api provides the public API of the EAB service.
package api

import (
	"context"

	"connectrpc.com/connect/v2"

	"github.com/hm-edu/eab-rest-interface/pkg/api/eab"
	"github.com/hm-edu/eab-rest-interface/pkg/database"
	commonApi "github.com/hm-edu/portal-common/api"
	"github.com/hm-edu/portal-common/gen/portal/v1/portalv1connect"
	"github.com/hm-edu/portal-common/rpc"

	"go.uber.org/zap"
)

// NewServer creates the server providing the public API.
func NewServer(logger *zap.Logger, config *commonApi.Config, provisionerID string) *rpc.Server {
	scopes := map[string]string{
		portalv1connect.EabServiceName: "EAB",
	}
	healthy := func(ctx context.Context) error {
		if err := database.DB.Internal.PingContext(ctx); err != nil {
			return err
		}
		return database.DB.NoSQLInternal.Ping()
	}
	return rpc.NewPublicServer(config, logger, scopes, healthy, func(server *connect.Server) {
		portalv1connect.RegisterEabServiceHandler(server, eab.NewHandler(provisionerID))
	})
}
