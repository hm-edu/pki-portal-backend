package ssl

import (
	"github.com/hm-edu/portal-common/portalapisconnect"
)

// Handler implements the SslService of the public API.
type Handler struct {
	domain portalapisconnect.DomainServiceClient
	ssl    portalapisconnect.SSLServiceClient
}

// NewHandler creates a new handler using the given internal services.
func NewHandler(domain portalapisconnect.DomainServiceClient, ssl portalapisconnect.SSLServiceClient) *Handler {
	return &Handler{
		domain: domain,
		ssl:    ssl,
	}
}
