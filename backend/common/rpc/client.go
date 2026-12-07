// Package rpc bundles the plumbing that is shared by all services for serving
// and calling Connect (https://connectrpc.com) APIs.
package rpc

import (
	"net/http"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// NewHTTPClient returns the HTTP client used for calling other services. The
// services talk plaintext to each other (the encryption is up to the service
// mesh), therefore HTTP/2 without TLS (h2c) is used.
func NewHTTPClient() *http.Client {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Client{
		Transport: &http.Transport{
			Protocols: protocols,
		},
	}
}

// BaseURL turns the address of a service into the base URL required by the
// Connect transport. Plain "host:port" addresses, as they were used for the
// former gRPC clients, are still accepted and are reached using plaintext.
func BaseURL(host string) string {
	if strings.Contains(host, "://") {
		return strings.TrimSuffix(host, "/")
	}
	return "http://" + host
}

// NewClient returns the client for calling the service running at host. The
// client is passed to the constructors of the generated service clients; a
// single client can be shared by all services provided by the same host.
//
// The gRPC protocol is used on the wire. Thereby the clients are still able
// to call services that are not yet served by Connect (which understands the
// gRPC, gRPC-Web and the Connect protocol) but by grpc-go.
//
// The size of the responses is not limited: Connect refuses messages larger
// than 4 MiB by default, which is exceeded by e.g. the list of all issued
// certificates. The clients only call the trusted services of the portal, so
// there is no need to protect them against overly large responses. (Servers
// keep the default limit for the requests they read.)
func NewClient(host string, interceptors ...connect.ClientInterceptor) *connect.Client {
	transport := connecthttp.NewTransport(NewHTTPClient(), BaseURL(host),
		connecthttp.WithGRPC(),
		connecthttp.WithReadMaxBytes(0),
	)
	return connect.NewClient(transport, interceptors...)
}
