package rpc

import (
	"net/http"

	"github.com/rs/cors"
)

// newCORS returns the CORS configuration for the given origins. It permits
// everything browsers need for calling the services using the Connect or the
// gRPC-Web protocol.
func newCORS(origins []string) *cors.Cors {
	return cors.New(cors.Options{
		AllowedOrigins: origins,
		AllowedMethods: []string{http.MethodGet, http.MethodPost, http.MethodOptions},
		AllowedHeaders: []string{
			"Authorization",
			"Content-Type",
			"Connect-Protocol-Version",
			"Connect-Timeout-Ms",
			"Grpc-Timeout",
			"X-Grpc-Web",
			"X-User-Agent",
			"X-Request-Id",
			// Distributed tracing of Sentry.
			"sentry-trace",
			"baggage",
		},
		ExposedHeaders: []string{
			"Grpc-Status",
			"Grpc-Message",
			"Grpc-Status-Details-Bin",
		},
		AllowCredentials: false,
		// Browsers may cache the result of the preflight requests.
		MaxAge: 7200,
	})
}
