package rpc

import (
	"context"

	"connectrpc.com/connect/v2"
	"github.com/TheZeroSlave/zapsentry"
	"github.com/getsentry/sentry-go"
	"github.com/hm-edu/domain-rest-interface/ent"
	"github.com/hm-edu/domain-rest-interface/pkg/model"
	"github.com/hm-edu/domain-rest-interface/pkg/store"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-common/helper"
	"github.com/hm-edu/portal-common/portalapisconnect"

	"go.uber.org/zap"
)

type domainAPIServer struct {
	portalapisconnect.UnimplementedDomainServiceHandler
	store  *store.DomainStore
	logger *zap.Logger
	admins []string
}

func newDomainAPIServer(store *store.DomainStore, logger *zap.Logger, admins []string) *domainAPIServer {
	return &domainAPIServer{store: store, logger: logger, admins: admins}
}

func (api *domainAPIServer) CheckPermission(ctx context.Context, req *pb.CheckPermissionRequest) (*pb.CheckPermissionResponse, error) {
	user := model.NormalizeUser(req.User)
	log := api.logger
	hub := sentry.GetHubFromContext(ctx)
	if hub == nil {
		hub = sentry.CurrentHub().Clone()
	}
	if hub != nil && hub.Scope() != nil {
		log = log.With(zapsentry.NewScopeFromScope(hub.Scope()))
		hub.Scope().SetUser(sentry.User{Email: user})
	}
	domains, err := api.store.ListDomains(ctx, user, true, false)
	if err != nil {
		log.Error("Checking permissions failed", zap.Strings("domains", req.Domains), zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error listing domains").WithCause(err)
	}
	log.Info("Checking permissions", zap.String("user", user), zap.Strings("domains", req.Domains))
	permissions := helper.Map(req.Domains, func(t string) *pb.Permission {
		if helper.Any(domains, func(d *ent.Domain) bool { return d.Fqdn == t }) {
			log.Info("Permission granted", zap.String("user", user), zap.String("domain", t))
			return &pb.Permission{Domain: t, Granted: true}
		}
		log.Info("Permission denied", zap.String("user", user), zap.String("domain", t))
		return &pb.Permission{Domain: t, Granted: false}
	})
	log.Info("Checked permissions", zap.String("user", user), zap.Any("permissions", permissions))
	resp := pb.CheckPermissionResponse{Permissions: permissions}

	return &resp, nil
}

func (api *domainAPIServer) CheckRegistration(ctx context.Context, req *pb.CheckRegistrationRequest) (*pb.CheckRegistrationResponse, error) {
	log := api.logger
	hub := sentry.GetHubFromContext(ctx)
	if hub == nil {
		hub = sentry.CurrentHub().Clone()
	}
	if hub != nil && hub.Scope() != nil {
		log = log.With(zapsentry.NewScopeFromScope(hub.Scope()))
	}

	log.Info("Checking registrations domains", zap.Strings("domains", req.Domains))
	domains, err := api.store.ListAllDomains(ctx, true)
	if err != nil {
		log.Error("Checking registrations failed", zap.Strings("domains", req.Domains), zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error listing domains").WithCause(err)
	}

	missing := helper.Where(req.Domains, func(t string) bool {
		return !helper.Any(domains, func(d string) bool {
			return d == t
		})
	})
	log.Info("Checked registrations", zap.Strings("domains", req.Domains), zap.Strings("missing", missing))
	return &pb.CheckRegistrationResponse{Missing: missing}, nil
}

func (api *domainAPIServer) ListDomains(ctx context.Context, req *pb.ListDomainsRequest) (*pb.ListDomainsResponse, error) {
	user := model.NormalizeUser(req.User)
	log := api.logger
	hub := sentry.GetHubFromContext(ctx)
	if hub == nil {
		hub = sentry.CurrentHub().Clone()
	}
	if hub != nil && hub.Scope() != nil {
		log = log.With(zapsentry.NewScopeFromScope(hub.Scope()))
		hub.Scope().SetUser(sentry.User{Email: user})
	}

	log.Info("Listing domains", zap.String("user", user))
	domains, err := api.store.ListDomains(ctx, user, req.Approved, helper.Contains(api.admins, user))
	if err != nil {
		log.Error("Listing domains failed", zap.String("user", user), zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error listing domains").WithCause(err)
	}
	log.Debug("Listed domains", zap.String("user", user), zap.Any("domains", domains))
	resp := pb.ListDomainsResponse{Domains: helper.Map(domains, func(t *ent.Domain) string { return t.Fqdn })}
	return &resp, nil
}
