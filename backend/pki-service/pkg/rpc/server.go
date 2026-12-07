package rpc

import (
	"connectrpc.com/connect/v2"

	"context"

	"connectrpc.com/grpchealth/v2"
	"github.com/getsentry/sentry-go"

	"github.com/hm-edu/pki-service/ent"
	"github.com/hm-edu/pki-service/pkg/acme"
	"github.com/hm-edu/pki-service/pkg/cfg"
	"github.com/hm-edu/portal-common/portalapisconnect"
	commonRpc "github.com/hm-edu/portal-common/rpc"

	"go.uber.org/zap"
)

// Config is the basic structure of the RPC configuration
type Config = commonRpc.Config

// NewServer creates a new server providing the SSL and the SMIME service.
func NewServer(config *Config, logger *zap.Logger, pkiCfg *cfg.PKIConfiguration, db *ent.Client) *commonRpc.Server {
	if config.SentryDSN != "" {
		if err := sentry.Init(sentry.ClientOptions{
			Dsn: config.SentryDSN,
			// Set TracesSampleRate to 1.0 to capture 100%
			// of transactions for performance monitoring.
			// We recommend adjusting this value in production,
			TracesSampleRate:   1.0,
			EnableTracing:      true,
			IgnoreTransactions: []string{"/" + grpchealth.HealthV1ServiceName + "/Check"},
		}); err != nil {
			logger.Warn("Sentry initialization failed", zap.Error(err))
		} else {
			logger.Info("Sentry initialized")
		}
	}

	// According to https://go.dev/src/net/http/client.go:
	// "Clients are safe for concurrent use by multiple goroutines."
	// => one http client is fine ;)

	// The HARICA clients are shared between the SSL and the SMIME server so
	// the sessions are reused across all requests. The initial login is
	// best-effort: HARICA outages must not prevent the service from starting.
	clients := newHaricaClients(pkiCfg, logger)

	// The ACME client (e.g. Let's Encrypt) is created once at startup so the
	// account and the ACME session are reused across all requests.
	var acmeClient *acme.Client
	if pkiCfg.SslCa == "letsencrypt" {
		dnsCfg, err := acme.LoadDNSConfig(pkiCfg.AcmeDNSConfig)
		if err != nil {
			logger.Fatal("failed to load ACME DNS config", zap.Error(err))
		}
		acmeClient, err = acme.NewClient(context.Background(), pkiCfg.AcmeEmail, pkiCfg.AcmeDirectory, pkiCfg.AcmeAccountKey, dnsCfg, logger)
		if err != nil {
			logger.Fatal("failed to create ACME client", zap.Error(err))
		}
	}

	return commonRpc.NewServer(config, logger, func(server *connect.Server) {
		portalapisconnect.RegisterSSLServiceHandler(server, newSslAPIServer(pkiCfg, db, clients, acmeClient))
		portalapisconnect.RegisterSmimeServiceHandler(server, newSmimeAPIServer(pkiCfg, db, clients))
	}, commonRpc.WithHealthChecker(NewHealthChecker()))
}
