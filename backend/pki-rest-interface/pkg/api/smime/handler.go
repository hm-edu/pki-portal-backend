package smime

import (
	"github.com/hm-edu/portal-apis/portalapisconnect"
	"github.com/hm-edu/portal-common/model"
)

// Handler implements the SmimeService of the public API.
type Handler struct {
	validator      *model.Validator
	smime          portalapisconnect.SmimeServiceClient
	rejectStudents bool
}

// NewHandler creates a new handler using the given internal service.
func NewHandler(smime portalapisconnect.SmimeServiceClient, rejectStudents bool) *Handler {
	return &Handler{
		validator:      model.NewValidator(),
		smime:          smime,
		rejectStudents: rejectStudents,
	}
}
