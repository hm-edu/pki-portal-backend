package rpc

import (
	"context"

	"connectrpc.com/connect/v2"
	"connectrpc.com/grpchealth/v2"
	"github.com/hm-edu/pki-service/pkg/database"
	"go.uber.org/zap"
)

// HealthChecker reports the service as healthy as long as the database is
// reachable.
type HealthChecker struct{}

var _ grpchealth.Checker = (*HealthChecker)(nil)

// Check performs a single health check.
func (s *HealthChecker) Check(ctx context.Context, _ *grpchealth.CheckRequest) (*grpchealth.CheckResponse, error) {
	zap.L().Debug("Serving the Check request for health check")
	err := database.DB.Internal.PingContext(ctx)
	if err != nil {
		zap.L().Error("Failed to ping the database", zap.Error(err))
		return nil, connect.NewError(connect.CodeUnavailable, "Service unavailable")
	}
	return &grpchealth.CheckResponse{Status: grpchealth.StatusServing}, nil
}

// NewHealthChecker returns a new HealthChecker.
func NewHealthChecker() *HealthChecker {
	return &HealthChecker{}
}
