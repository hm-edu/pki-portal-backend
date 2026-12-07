package rpc

import (
	commonRpc "github.com/hm-edu/portal-common/rpc"

	"go.uber.org/zap"
)

// Config is the basic structure of the RPC configuration
type Config struct {
	Port        int    `mapstructure:"grpc-port"`
	ServiceName string `mapstructure:"grpc-service-name"`
	SentryDSN   string `mapstructure:"sentry_dsn"`
}

// NewServer creates a new server. The service does not provide any API
// besides the health checks.
func NewServer(config *Config, logger *zap.Logger) *commonRpc.Server {
	commonRpc.InitSentry(logger, config.SentryDSN)
	return commonRpc.NewServer(&commonRpc.Config{
		Port:        config.Port,
		ServiceName: config.ServiceName,
		SentryDSN:   config.SentryDSN,
	}, logger, nil)
}
