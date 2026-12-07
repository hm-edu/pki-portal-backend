package model

import (
	"github.com/hm-edu/domain-rest-interface/ent"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/helper"
)

// DomainToOutput converts the internal domain model to the representation of
// the public API. The permissions are not set.
func DomainToOutput(d *ent.Domain) *portalv1.Domain {
	return &portalv1.Domain{
		Id:          int32(d.ID),
		Fqdn:        d.Fqdn,
		Owner:       d.Owner,
		Approved:    d.Approved,
		Delegations: helper.Map(d.Edges.Delegations, DelegationToOutput),
		Permissions: &portalv1.DomainPermissions{},
	}
}

// DelegationToOutput converts the internal delegation model to the
// representation of the public API.
func DelegationToOutput(d *ent.Delegation) *portalv1.Delegation {
	return &portalv1.Delegation{Id: int32(d.ID), User: d.User}
}
