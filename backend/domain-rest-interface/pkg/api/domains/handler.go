package domains

import (
	"github.com/hm-edu/domain-rest-interface/pkg/store"
	"github.com/hm-edu/portal-common/model"
	"github.com/hm-edu/portal-common/portalapisconnect"
)

// Handler implements the DomainsService of the public API.
type Handler struct {
	domainStore *store.DomainStore
	pkiService  portalapisconnect.SSLServiceClient
	validator   *model.Validator
	admins      []string
}

// NewHandler creates a new handler acting on the given domain storage.
func NewHandler(ds *store.DomainStore, pkiSerivce portalapisconnect.SSLServiceClient, admins []string) *Handler {
	v := model.NewValidator()
	return &Handler{
		domainStore: ds,
		validator:   v,
		pkiService:  pkiSerivce,
		admins:      admins,
	}
}
