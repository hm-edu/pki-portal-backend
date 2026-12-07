package domains

import (
	"context"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/getsentry/sentry-go"
	"github.com/hm-edu/domain-rest-interface/ent"
	"github.com/hm-edu/domain-rest-interface/pkg/model"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-common/auth"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/helper"
	"github.com/hm-edu/portal-common/logging"
	"golang.org/x/net/publicsuffix"

	"go.uber.org/zap"
)

// ListDomains lists all domains that are either owned or delegated, or a child
// of an owned or delegated domain.
func (h *Handler) ListDomains(ctx context.Context, _ *portalv1.ListDomainsRequest) (*portalv1.ListDomainsResponse, error) {
	logger := logging.FromContext(ctx)

	user, err := userFromContext(ctx)
	if err != nil {
		logger.Error("Failed to get user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	domains, err := h.enumerateDomains(ctx, user, logger)
	if err != nil {
		logger.Error("Listing domains failed", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while listing domains").WithCause(err)
	}
	logger.Debug("Listing domains", zap.Int("count", len(domains)), zap.Any("domains", domains))
	return &portalv1.ListDomainsResponse{Domains: domains}, nil
}

func (h *Handler) enumerateDomains(ctx context.Context, user string, logger *zap.Logger) ([]*portalv1.Domain, error) {

	admin := helper.Contains(h.admins, user)

	domains, err := h.domainStore.ListDomains(ctx, user, false, admin)
	if err != nil {
		logger.Error("Listing domains failed", zap.Error(err))
		return nil, err
	}

	approvedDomains, err := h.domainStore.ListDomains(ctx, user, true, admin)
	if err != nil {
		logger.Error("Listing domains failed", zap.Error(err))
		return nil, err
	}
	results := []*portalv1.Domain{}

	filtered := helper.Where(approvedDomains, func(t *ent.Domain) bool { return t.Approved })

	certificates, err := h.pkiService.ListCertificates(ctx, &pb.ListSslRequest{IncludePartial: true, Domains: helper.Map(filtered, func(t *ent.Domain) string { return t.Fqdn })})
	if err != nil {
		logger.Error("Listing certificates failed", zap.Error(err))
		return nil, err
	}

	for _, domain := range domains {
		item := model.DomainToOutput(domain)
		// Users may always delete their own domains and transfer it.
		if strings.EqualFold(item.Owner, user) || admin {
			item.Permissions.CanDelete = true
			if item.Approved || admin {
				item.Permissions.CanTransfer = true
				item.Permissions.CanDelegate = true
			}
		}

		// Users may transfer or delete child domains
		if helper.Any(filtered, func(i *ent.Domain) bool { return strings.HasSuffix(domain.Fqdn, "."+i.Fqdn) }) {
			// Users may approve child domains
			if !item.Approved {
				item.Permissions.CanApprove = true
			}
			item.Permissions.CanDelete = true
			item.Permissions.CanTransfer = true
			item.Permissions.CanDelegate = true
		} else {
			// There is no upper domain for this user -> Prevent deletion (if not admin and not tld+1)
			if item.Permissions.CanDelete && item.Approved || !admin {
				if domain, err := publicsuffix.EffectiveTLDPlusOne(item.Fqdn); err == nil && domain != item.Fqdn {
					item.Permissions.CanDelete = false
				}
			}
		}
		if item.Permissions.CanDelete {
			matchingCerts := helper.Where(certificates.Items, func(t *pb.SslCertificateDetails) bool {
				return t.Status != "Revoked" && t.Status != "Expired" && helper.Contains(t.SubjectAlternativeNames, item.Fqdn) && t.Ca != "sectigo"
			})
			if len(matchingCerts) > 0 {
				for _, cert := range matchingCerts {
					if cert.Status == "Invalid" {
						continue
					}
					for _, name := range cert.SubjectAlternativeNames {
						if !helper.Any(filtered, func(i *ent.Domain) bool { return i.Fqdn == name }) {
							logger.Info("Denying deletion of domain. Domain has certificate without domain permission for user.", zap.Int32("cert_id", cert.Id), zap.Int32("db_id", cert.DbId), zap.String("serial", cert.Serial), zap.String("domain", domain.Fqdn), zap.String("san", name), zap.String("user", user))
							item.Permissions.CanDelete = false
							break
						}
					}
					if !item.Permissions.CanDelete {
						break
					}
				}
			}
		}
		results = append(results, item)
	}
	return results, nil
}

// CreateDomain creates a new domain if the FQDN is not already taken. The
// domain is approved automatically in case the user owns an upper zone or an
// upper zone was already delegated to the user.
func (h *Handler) CreateDomain(ctx context.Context, req *portalv1.CreateDomainRequest) (*portalv1.CreateDomainResponse, error) {
	logger := logging.FromContext(ctx)

	user, err := userFromContext(ctx)
	if err != nil {
		logger.Error("Failed to get user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	if err := h.validator.Validate(&struct {
		FQDN string `validate:"required,fqdn"`
	}{FQDN: req.GetFqdn()}); err != nil {
		logger.Error("Validating request failed", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}
	logger = logger.With(zap.String("fqdn", req.GetFqdn()))

	allDomains, err := h.domainStore.ListAllDomains(ctx, false)
	if err != nil {
		logger.Error("Listing domains failed", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Failed to list domains").WithCause(err)
	}
	if helper.Contains(allDomains, req.GetFqdn()) {
		logger.Error("Domain already exists", zap.String("fqdn", req.GetFqdn()))
		return nil, connect.NewError(connect.CodeAlreadyExists, "Domain already exists")
	}

	domain := ent.Domain{Owner: user, Fqdn: req.GetFqdn()}

	domains, err := h.domainStore.ListDomains(ctx, user, true, false)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	if helper.Any(domains, func(i *ent.Domain) bool { return i.Approved && strings.HasSuffix(domain.Fqdn, "."+i.Fqdn) }) || helper.Contains(h.admins, user) {
		logger.Info("Auto approving domain request")
		domain.Approved = true
	}
	logger.Info("Creating domain", zap.Bool("approved", domain.Approved), zap.String("owner", domain.Owner))
	created, err := h.domainStore.Create(ctx, &domain)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}
	item := model.DomainToOutput(created)
	item.Permissions.CanDelete = true
	if item.Approved {
		item.Permissions.CanTransfer = true
		item.Permissions.CanDelegate = true
	}

	return &portalv1.CreateDomainResponse{Domain: item}, nil
}

// DeleteDomain deletes a domain. The certificates of the domain are revoked
// and are no longer accessible.
func (h *Handler) DeleteDomain(ctx context.Context, req *portalv1.DeleteDomainRequest) (*portalv1.DeleteDomainResponse, error) {
	logger := logging.FromContext(ctx)

	item, err := h.evaluatePermission(ctx, req.GetId(), logger, func(d *portalv1.Domain) bool { return d.Permissions.CanDelete })
	if err != nil {
		return nil, err
	}

	if item.Approved {
		_, err := h.pkiService.RevokeCertificate(ctx, &pb.RevokeSslRequest{Identifier: &pb.RevokeSslRequest_CommonName{CommonName: item.Fqdn}, Reason: fmt.Sprintf("Domain '%s' deleted in PKI-Portal", item.Fqdn)})
		if err != nil {
			logger.Error("Failed to revoke certificate", zap.Error(err))
			return nil, connect.NewError(connect.CodeInternal, "Failed to revoke certificate").WithCause(err)
		}
	}

	logger.Info("Deleting domain", zap.String("fqdn", item.Fqdn))
	if err := h.domainStore.Delete(ctx, int(item.Id)); err != nil {
		logger.Error("Deleting domain failed", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Error while deleting domains").WithCause(err)
	}
	return &portalv1.DeleteDomainResponse{}, nil
}

// evaluatePermission looks up the domain with the given ID in the domains of
// the user and checks whether the requested operation is permitted.
func (h *Handler) evaluatePermission(ctx context.Context, id int32, logger *zap.Logger, predicate func(*portalv1.Domain) bool) (*portalv1.Domain, error) {
	user, err := userFromContext(ctx)
	if err != nil {
		logger.Error("Failed to get user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}
	logger = logger.With(zap.Int32("domain_id", id))
	domains, err := h.enumerateDomains(ctx, user, logger)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, "Error listing domains").WithCause(err)
	}

	item := helper.First(domains, func(i *portalv1.Domain) bool { return i.Id == id })
	if item == nil {
		return nil, connect.NewError(connect.CodeNotFound, "Domain not found")
	}
	if !predicate(item) {
		return nil, connect.NewError(connect.CodePermissionDenied, "Operation not allowed")
	}
	return item, nil
}

// ApproveDomain approves an outstanding domain request.
func (h *Handler) ApproveDomain(ctx context.Context, req *portalv1.ApproveDomainRequest) (*portalv1.ApproveDomainResponse, error) {
	logger := logging.FromContext(ctx)

	item, err := h.evaluatePermission(ctx, req.GetId(), logger, func(d *portalv1.Domain) bool { return d.Permissions.CanApprove })
	if err != nil {
		return nil, err
	}

	logger.Info("Approving domain", zap.String("fqdn", item.Fqdn))
	updated, err := h.domainStore.Approve(ctx, int(item.Id))
	if err != nil {
		logger.Error("Approving domain failed", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while approving domain").WithCause(err)
	}

	return &portalv1.ApproveDomainResponse{Domain: model.DomainToOutput(updated)}, nil
}

// TransferDomain transfers a domain to a new owner. Transferring is only
// possible if the user is either the owner of the domain itself or responsible
// for one of the parent zones.
func (h *Handler) TransferDomain(ctx context.Context, req *portalv1.TransferDomainRequest) (*portalv1.TransferDomainResponse, error) {
	logger := logging.FromContext(ctx)

	owner := model.NormalizeUser(req.GetOwner())
	if owner == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request")
	}

	item, err := h.evaluatePermission(ctx, req.GetId(), logger, func(d *portalv1.Domain) bool { return d.Permissions.CanTransfer })
	if err != nil {
		return nil, err
	}
	logger.Info("Transferring domain", zap.String("fqdn", item.Fqdn), zap.String("owner", owner))

	updated, err := h.domainStore.Owner(ctx, int(item.Id), owner)
	if err != nil {
		logger.Error("Transferring domain failed", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Transferring domain failed").WithCause(err)
	}

	return &portalv1.TransferDomainResponse{Domain: model.DomainToOutput(updated)}, nil
}

// DeleteDelegation deletes an existing delegation.
func (h *Handler) DeleteDelegation(ctx context.Context, req *portalv1.DeleteDelegationRequest) (*portalv1.DeleteDelegationResponse, error) {
	logger := logging.FromContext(ctx)

	item, err := h.evaluatePermission(ctx, req.GetId(), logger, func(d *portalv1.Domain) bool { return d.Permissions.CanDelegate })
	if err != nil {
		return nil, err
	}

	delegationID := req.GetDelegation()
	delegation := helper.First(item.Delegations, func(t *portalv1.Delegation) bool { return delegationID == t.Id })
	if delegation == nil {
		logger.Error("Delegation not found", zap.Int32("delegation", delegationID))
		return nil, connect.NewError(connect.CodeNotFound, "Delegation not found")
	}
	logger.Info("Deleting delegation", zap.String("fqdn", item.Fqdn), zap.Int32("delegation", delegationID), zap.String("owner", delegation.User))
	updated, err := h.domainStore.DeleteDelegation(ctx, int(item.Id), int(delegationID))
	if err != nil {
		logger.Error("Deleting delegation failed", zap.Error(err))
		return nil, connect.NewError(connect.CodeNotFound, "Deleting delegation failed").WithCause(err)
	}

	return &portalv1.DeleteDelegationResponse{Domain: model.DomainToOutput(updated)}, nil
}

// AddDelegation adds a new delegation to an existing domain.
func (h *Handler) AddDelegation(ctx context.Context, req *portalv1.AddDelegationRequest) (*portalv1.AddDelegationResponse, error) {
	logger := logging.FromContext(ctx)

	delegate := model.NormalizeUser(req.GetUser())
	if delegate == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request")
	}
	item, err := h.evaluatePermission(ctx, req.GetId(), logger, func(d *portalv1.Domain) bool { return d.Permissions.CanDelegate })
	if err != nil {
		return nil, err
	}
	exists := helper.Any(item.Delegations, func(t *portalv1.Delegation) bool { return strings.EqualFold(t.User, delegate) })
	if exists || strings.EqualFold(item.Owner, delegate) {
		logger.Error("Delegation already exists", zap.String("fqdn", item.Fqdn), zap.String("owner", delegate))
		return nil, connect.NewError(connect.CodeAlreadyExists, "Delegation already exists")
	}
	logger.Info("Adding delegation", zap.String("fqdn", item.Fqdn), zap.String("owner", delegate))
	updated, err := h.domainStore.AddDelegation(ctx, int(item.Id), delegate)
	if err != nil {
		logger.Error("Adding delegation failed", zap.Error(err))
		return nil, connect.NewError(connect.CodeNotFound, "Adding delegation failed").WithCause(err)
	}

	return &portalv1.AddDelegationResponse{Domain: model.DomainToOutput(updated)}, nil
}

// userFromContext extracts the user from the token of the call and normalizes
// it, so that it can be compared with stored owners and delegations. The user
// is also attached to the Sentry scope of the call.
func userFromContext(ctx context.Context) (string, error) {
	user, err := auth.UserFromContext(ctx)
	if err != nil {
		return "", err
	}
	user = model.NormalizeUser(user)
	if hub := sentry.GetHubFromContext(ctx); hub != nil {
		hub.ConfigureScope(func(scope *sentry.Scope) {
			scope.SetUser(sentry.User{Email: user})
		})
	}
	return user, nil
}
