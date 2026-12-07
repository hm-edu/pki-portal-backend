package ssl

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/getsentry/sentry-go"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-common/auth"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/helper"
	"github.com/hm-edu/portal-common/logging"

	"go.uber.org/zap"
)

// ListActiveCertificates lists the active certificates of a single domain.
func (h *Handler) ListActiveCertificates(ctx context.Context, req *portalv1.ListActiveSslCertificatesRequest) (*portalv1.ListActiveSslCertificatesResponse, error) {
	logger := logging.FromContext(ctx)
	hub := hubFromContext(ctx)

	user, err := userFromContext(ctx, hub)
	if err != nil {
		logger.Error("error getting user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	domain := req.GetDomain()
	if domain == "" {
		logger.Warn("no domain provided")
		return nil, connect.NewError(connect.CodeInvalidArgument, "No domain provided")
	}
	hub.AddBreadcrumb(&sentry.Breadcrumb{Level: sentry.LevelInfo, Message: "Loading domains"}, nil)
	domains, err := h.domain.ListDomains(ctx, &pb.ListDomainsRequest{User: user, Approved: true})
	if err != nil {
		logger.Error("error getting domains", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while listing certificates").WithCause(err)
	}

	if !helper.Contains(domains.Domains, domain) {
		logger.Warn("domain not found. Usage not allowed.", zap.String("domain", domain))
		return nil, connect.NewError(connect.CodePermissionDenied, "You are not authorized to use this domain")
	}

	hub.AddBreadcrumb(&sentry.Breadcrumb{Level: sentry.LevelInfo, Message: "Loading certificates"}, nil)
	logger.Info("fetching certificates", zap.Strings("domains", domains.Domains))
	certs, err := h.ssl.ListCertificates(ctx, &pb.ListSslRequest{IncludePartial: true, Domains: []string{domain}})
	if err != nil {
		logger.Error("error while listing certificates", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while listing certificates").WithCause(err)
	}
	active := make([]*portalv1.SslCertificate, 0)
	for _, cert := range certs.Items {
		if cert.Status == "Issued" && cert.Ca == "harica" {
			permitted := true
			for _, san := range cert.SubjectAlternativeNames {
				if !helper.Contains(domains.Domains, san) {
					logger.Warn("domain not found. Usage not allowed.", zap.String("domain", san))
					permitted = false
					break
				}
			}
			if permitted {
				active = append(active, certificateToOutput(cert))
			}
		}
	}
	return &portalv1.ListActiveSslCertificatesResponse{Certificates: active}, nil
}

// ListCertificates lists the certificates of all domains of the user.
func (h *Handler) ListCertificates(ctx context.Context, _ *portalv1.ListSslCertificatesRequest) (*portalv1.ListSslCertificatesResponse, error) {
	logger := logging.FromContext(ctx)
	hub := hubFromContext(ctx)

	user, err := userFromContext(ctx, hub)
	if err != nil {
		logger.Error("error getting user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	hub.AddBreadcrumb(&sentry.Breadcrumb{Level: sentry.LevelInfo, Message: "Loading domains"}, nil)
	domains, err := h.domain.ListDomains(ctx, &pb.ListDomainsRequest{User: user, Approved: true})
	if err != nil {
		logger.Error("error getting domains", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while listing certificates").WithCause(err)
	}
	logger.Debug("fetching certificates", zap.Strings("domains", domains.Domains))
	hub.AddBreadcrumb(&sentry.Breadcrumb{Level: sentry.LevelInfo, Message: "Loading certificates"}, nil)
	certs, err := h.ssl.ListCertificates(ctx, &pb.ListSslRequest{IncludePartial: false, Domains: domains.Domains})
	if err != nil {
		logger.Error("error while listing certificates", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while listing certificates").WithCause(err)
	}
	return &portalv1.ListSslCertificatesResponse{Certificates: helper.Map(certs.Items, certificateToOutput)}, nil
}

// RevokeCertificate revokes a certificate. All names of the certificate must
// belong to the user.
func (h *Handler) RevokeCertificate(ctx context.Context, req *portalv1.RevokeSslCertificateRequest) (*portalv1.RevokeSslCertificateResponse, error) {
	logger := logging.FromContext(ctx)
	hub := hubFromContext(ctx)

	user, err := userFromContext(ctx, hub)
	if err != nil {
		logger.Error("error getting user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	if req.GetSerial() == "" || req.GetReason() == "" {
		logger.Error("error while validating request")
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request")
	}

	logger.Info("trying to revoke certificate", zap.String("serial", req.GetSerial()), zap.String("reason", req.GetReason()))
	details, err := h.ssl.CertificateDetails(ctx, &pb.CertificateDetailsRequest{Serial: req.GetSerial()})
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error while revoking certificate", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while revoking certificate").WithCause(err)
	}

	domains, err := h.domain.ListDomains(ctx, &pb.ListDomainsRequest{User: user, Approved: true})
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error listing domains for certificate revocation", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while revoking certificate").WithCause(err)
	}

	for _, certDomain := range details.SubjectAlternativeNames {
		if !helper.Contains(domains.Domains, certDomain) {
			logger.Warn("domain not found. Revocation not allowed.", zap.String("domain", certDomain))
			return nil, connect.NewError(connect.CodePermissionDenied, "You are not authorized to revoke this certificate")
		}
	}

	_, err = h.ssl.RevokeCertificate(ctx, &pb.RevokeSslRequest{Identifier: &pb.RevokeSslRequest_Serial{Serial: req.GetSerial()}, Reason: req.GetReason()})
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error while revoking certificate", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while revoking certificate").WithCause(err)
	}
	logger.Info("certificate revoked", zap.String("serial", req.GetSerial()))
	return &portalv1.RevokeSslCertificateResponse{}, nil
}

// IssueCertificate handles a provided CSR. The validity of the CSR and the
// permissions of the user for all contained names are checked before the CSR
// is passed to the CA. The call blocks until the certificate is issued.
func (h *Handler) IssueCertificate(ctx context.Context, req *portalv1.IssueSslCertificateRequest) (*portalv1.IssueSslCertificateResponse, error) {
	resp, err := h.issue(ctx, req.GetCsr(), true)
	if err != nil {
		return nil, err
	}
	return &portalv1.IssueSslCertificateResponse{Certificate: resp.GetCertificate()}, nil
}

// RequestCertificate handles a provided CSR like IssueCertificate, but does
// not wait for the CA: unless the certificate is issued right away, only the
// transaction to pass to CollectCertificate is returned.
func (h *Handler) RequestCertificate(ctx context.Context, req *portalv1.RequestSslCertificateRequest) (*portalv1.RequestSslCertificateResponse, error) {
	resp, err := h.issue(ctx, req.GetCsr(), false)
	if err != nil {
		return nil, err
	}
	if resp.GetCertificate() != "" {
		return &portalv1.RequestSslCertificateResponse{Certificate: resp.GetCertificate()}, nil
	}
	if resp.GetTransactionId() == "" {
		logging.FromContext(ctx).Error("neither a certificate nor a transaction returned")
		return nil, connect.NewError(connect.CodeInternal, "Internal Error while processing the request.")
	}
	return &portalv1.RequestSslCertificateResponse{TransactionId: resp.GetTransactionId()}, nil
}

// CollectCertificate collects a certificate requested by RequestCertificate.
// Every call triggers a single attempt, so an empty response is returned as
// long as the certificate is not issued yet.
func (h *Handler) CollectCertificate(ctx context.Context, req *portalv1.CollectSslCertificateRequest) (*portalv1.CollectSslCertificateResponse, error) {
	logger := logging.FromContext(ctx)
	hub := hubFromContext(ctx)

	user, err := userFromContext(ctx, hub)
	if err != nil {
		logger.Error("error getting user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}
	if req.GetTransactionId() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "No transaction provided")
	}
	logger = logger.With(zap.String("transaction_id", req.GetTransactionId()))

	resp, err := h.ssl.CollectCertificate(ctx, &pb.CollectSslRequest{TransactionId: req.GetTransactionId()})
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeNotFound:
			return nil, connect.NewError(connect.CodeNotFound, "Unknown transaction").WithCause(err)
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
			// A single attempt failed, the client is expected to try again.
			logger.Warn("collecting certificate failed", zap.Error(err))
			return nil, connect.NewError(connect.CodeUnavailable, "Collecting the certificate failed, please try again").WithCause(err)
		}
		hub.CaptureException(err)
		logger.Error("error while collecting certificate", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Internal Error while processing the request.").WithCause(err)
	}
	if resp.GetCertificate() == "" {
		return &portalv1.CollectSslCertificateResponse{}, nil
	}

	// The transaction does not tell who requested the certificate. So the
	// certificate is only handed out if the user (still) holds all its names.
	sans, err := certificateNames(resp.GetCertificate())
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error while parsing collected certificate", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Internal Error while processing the request.").WithCause(err)
	}
	if err := h.checkPermission(ctx, user, sans, "You are not authorized to collect this certificate."); err != nil {
		return nil, err
	}
	return &portalv1.CollectSslCertificateResponse{Certificate: resp.GetCertificate()}, nil
}

// issue validates the CSR, checks the permissions of the user for all
// contained names and passes the CSR to the CA.
func (h *Handler) issue(ctx context.Context, csrPEM string, wait bool) (*pb.IssueSslResponse, error) {
	logger := logging.FromContext(ctx)
	hub := hubFromContext(ctx)

	user, err := userFromContext(ctx, hub)
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error getting user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	if csrPEM == "" {
		logger.Error("error while parsing csr: no csr provided")
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request")
	}

	block, _ := pem.Decode([]byte(csrPEM))
	if block == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request. CSR has invalid format.")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		logger.Error("error while parsing csr", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request. CSR has invalid format.").WithCause(err)
	}

	// Validate the CSR
	if err := csr.CheckSignature(); err != nil {
		hub.CaptureException(err)
		logger.Error("error while parsing csr", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request. CSR has invalid signature.").WithCause(err)
	}

	// Get the public key from the CSR
	if pubKey, ok := csr.PublicKey.(*rsa.PublicKey); ok {
		if size := pubKey.Size() * 8; size < 2048 {
			logger.Warn("Invalid key length", zap.String("key_length", fmt.Sprintf("%d", size)))
			return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request. RSA key length must be greater than 2048.")
		}
	}

	sans := make([]string, 0, len(csr.DNSNames)+len(csr.IPAddresses)+len(csr.URIs)+1)
	if csr.Subject.CommonName != "" {
		sans = append(sans, csr.Subject.CommonName)
	}
	sans = append(sans, csr.DNSNames...)
	for _, ip := range csr.IPAddresses {
		sans = append(sans, ip.String())
	}
	for _, u := range csr.URIs {
		sans = append(sans, u.String())
	}
	if len(sans) == 0 {
		logger.Info("no SANs found in CSR")
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request. No SANs found in CSR")
	}

	if err := h.checkPermission(ctx, user, sans, "You are not authorized to issue this certificate."); err != nil {
		return nil, err
	}

	resp, err := h.ssl.IssueCertificate(ctx, &pb.IssueSslRequest{Csr: csrPEM, SubjectAlternativeNames: sans, Issuer: user, Source: "API", WaitForIssue: wait})
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error while processing CSR", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Internal Error while processing the request.").WithCause(err)
	}
	return resp, nil
}

// checkPermission ensures the user is allowed to use all the given names.
func (h *Handler) checkPermission(ctx context.Context, user string, sans []string, denied string) error {
	logger := logging.FromContext(ctx)
	permissions, err := h.domain.CheckPermission(ctx, &pb.CheckPermissionRequest{User: user, Domains: sans})
	if err != nil {
		hubFromContext(ctx).CaptureException(err)
		logger.Error("error while checking permissions", zap.Error(err))
		return connect.NewError(connect.CodeInternal, "Error while checking permissions").WithCause(err)
	}
	missing := helper.Map(helper.Where(permissions.Permissions, func(t *pb.Permission) bool { return !t.Granted }), func(t *pb.Permission) string { return t.Domain })
	logger.Info("permissions checked", zap.Strings("missing", missing), zap.Strings("domains", sans))
	if len(missing) > 0 {
		return connect.NewError(connect.CodePermissionDenied, denied+" Missing permissions for domains: "+strings.Join(missing, ", "))
	}
	return nil
}

// certificateNames returns all names of the first certificate of a PEM
// encoded chain.
func certificateNames(chain string) ([]string, error) {
	block, _ := pem.Decode([]byte(chain))
	if block == nil {
		return nil, errors.New("no certificate found")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	sans := make([]string, 0, len(cert.DNSNames)+len(cert.IPAddresses)+len(cert.URIs)+1)
	if cert.Subject.CommonName != "" {
		sans = append(sans, cert.Subject.CommonName)
	}
	for _, name := range cert.DNSNames {
		if !slices.Contains(sans, name) {
			sans = append(sans, name)
		}
	}
	for _, ip := range cert.IPAddresses {
		sans = append(sans, ip.String())
	}
	for _, u := range cert.URIs {
		sans = append(sans, u.String())
	}
	if len(sans) == 0 {
		return nil, errors.New("certificate without names")
	}
	return sans, nil
}

// certificateToOutput converts a certificate of the internal PKI service to
// the representation of the public API.
func certificateToOutput(cert *pb.SslCertificateDetails) *portalv1.SslCertificate {
	return &portalv1.SslCertificate{
		Id:                      cert.GetId(),
		CommonName:              cert.GetCommonName(),
		Status:                  cert.GetStatus(),
		Serial:                  cert.GetSerial(),
		SubjectAlternativeNames: cert.GetSubjectAlternativeNames(),
		Expires:                 cert.GetExpires(),
		NotBefore:               cert.GetNotBefore(),
		IssuedBy:                cert.GetIssuedBy(),
		Created:                 cert.GetCreated(),
		Source:                  cert.GetSource(),
		DbId:                    cert.GetDbId(),
		Ca:                      cert.GetCa(),
		TransactionId:           cert.GetTransactionId(),
	}
}

// hubFromContext returns the Sentry hub of the call.
func hubFromContext(ctx context.Context) *sentry.Hub {
	if hub := sentry.GetHubFromContext(ctx); hub != nil {
		return hub
	}
	return sentry.CurrentHub().Clone()
}

// userFromContext extracts the user from the token of the call and attaches
// it to the Sentry scope of the call.
func userFromContext(ctx context.Context, hub *sentry.Hub) (string, error) {
	user, err := auth.UserFromContext(ctx)
	if err != nil {
		return "", err
	}
	hub.ConfigureScope(func(scope *sentry.Scope) {
		scope.SetUser(sentry.User{Email: user})
	})
	return user, nil
}
