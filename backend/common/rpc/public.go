package rpc

import (
	"context"
	"encoding/json"
	"net"
	"net/http"

	"connectrpc.com/connect/v2"
	"github.com/hm-edu/portal-common/api"
	"github.com/hm-edu/portal-common/auth"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/gen/portal/v1/portalv1connect"
	"github.com/hm-edu/portal-common/interceptor"
	"go.uber.org/zap"
)

// NewPublicServer creates the server providing the public API of a service,
// i.e. the API used by the web frontend and other clients of the users.
//
// In contrast to the servers providing the internal APIs, all calls must
// carry a valid access token and the requests are validated against the
// rules of their proto definitions. scopes maps the fully qualified names of the
// services to the scope a token needs for calling them. Besides the services
// registered by the passed function the server provides the UserService and
// the plain HTTP endpoints /healthz and /readyz used for probing the service;
// healthy reports whether the service is able to serve requests.
func NewPublicServer(config *api.Config, logger *zap.Logger, scopes map[string]string, healthy func(context.Context) error, register func(*connect.Server), opts ...ServerOption) *Server {
	parser, err := auth.NewTokenParser(config.JwksURI, config.Audience)
	if err != nil {
		logger.Fatal("fetching jwk set failed", zap.Error(err))
	}
	return newPublicServer(config, logger, parser, scopes, healthy, register, opts...)
}

func newPublicServer(config *api.Config, logger *zap.Logger, parser auth.TokenParser, scopes map[string]string, healthy func(context.Context) error, register func(*connect.Server), opts ...ServerOption) *Server {
	logger = InitSentry(logger, config.SentryDSN)
	validate, err := interceptor.ValidateServer()
	if err != nil {
		logger.Fatal("creating request validator failed", zap.Error(err))
	}
	opts = append([]ServerOption{
		WithAddr(net.JoinHostPort(config.Host, config.Port)),
		// Only authenticated callers learn why a request is invalid.
		WithInterceptors(auth.ServerInterceptor(parser, scopes), validate),
		WithCORS(config.CorsAllowedOrigins),
		// Reflection would describe every message compiled into the binary,
		// including the internal APIs.
		WithoutReflection(),
		WithHTTPHandler("GET /healthz", healthzHandler(logger, healthy)),
		WithHTTPHandler("GET /readyz", statusHandler(http.StatusOK)),
	}, opts...)
	return NewServer(&Config{}, logger, func(server *connect.Server) {
		portalv1connect.RegisterUserServiceHandler(server, userService{})
		register(server)
	}, opts...)
}

// userService implements the UserService, which is the same for all public
// APIs.
type userService struct{}

func (userService) WhoAmI(ctx context.Context, _ *portalv1.WhoAmIRequest) (*portalv1.WhoAmIResponse, error) {
	user, err := auth.UserFromContext(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}
	return &portalv1.WhoAmIResponse{Email: user}, nil
}

func healthzHandler(logger *zap.Logger, healthy func(context.Context) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if healthy != nil {
			if err := healthy(r.Context()); err != nil {
				logger.Error("Health check failed", zap.Error(err))
				writeStatus(w, http.StatusServiceUnavailable)
				return
			}
		}
		writeStatus(w, http.StatusOK)
	})
}

func statusHandler(status int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, status)
	})
}

func writeStatus(w http.ResponseWriter, status int) {
	text := "OK"
	if status != http.StatusOK {
		text = http.StatusText(status)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": text})
}
