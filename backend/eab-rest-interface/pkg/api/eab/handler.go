package eab

// Handler implements the EabService of the public API.
type Handler struct {
	provisionerID string
}

// NewHandler creates a new handler managing the keys of the given ACME
// provisioner.
func NewHandler(provisionerID string) *Handler {
	return &Handler{provisionerID: provisionerID}
}
