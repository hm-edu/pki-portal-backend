package domains

import (
	"github.com/hm-edu/domain-rest-interface/pkg/store"
	"github.com/hm-edu/portal-apis/portalapisconnect"
)

// Handler implements the DomainsService of the public API.
type Handler struct {
	domainStore *store.DomainStore
	pkiService  portalapisconnect.SSLServiceClient
	admins      []string
}

// NewHandler creates a new handler acting on the given domain storage.
func NewHandler(ds *store.DomainStore, pkiSerivce portalapisconnect.SSLServiceClient, admins []string) *Handler {
	return &Handler{
		domainStore: ds,
		pkiService:  pkiSerivce,
		admins:      admins,
	}
}
