package smime

import (
	"context"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"

	"connectrpc.com/connect/v2"
	"github.com/getsentry/sentry-go"
	pb "github.com/hm-edu/portal-apis"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/helper"
	"github.com/hm-edu/portal-common/logging"
	commonModel "github.com/hm-edu/portal-common/model"

	"go.uber.org/zap"
)

// ListCertificates lists the certificates of one of the e-mail addresses of
// the user.
func (h *Handler) ListCertificates(ctx context.Context, req *portalv1.ListSmimeCertificatesRequest) (*portalv1.ListSmimeCertificatesResponse, error) {
	logger := logging.FromContext(ctx)
	hub := hubFromContext(ctx)

	user, err := h.userFromContext(ctx, hub)
	if err != nil {
		return nil, err
	}

	// use requested email if provided, otherwise use the user's primary email
	requestedEmail := user.Email
	if len(req.GetEmail()) > 0 {
		requestedEmail = req.GetEmail()
	}

	// check if the requested email belongs to the user
	if requestedEmail != user.Email && !helper.Contains(user.AdditionalSmimeEmails, requestedEmail) {
		return nil, connect.NewError(connect.CodePermissionDenied, "You are not authorized to use this email.")
	}

	logger.Debug("requesting smime certificates")
	certs, err := h.smime.ListCertificates(ctx, &pb.ListSmimeRequest{Email: requestedEmail})
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error requesting smime certificates", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error while listing certificates").WithCause(err)
	}
	return &portalv1.ListSmimeCertificatesResponse{Certificates: helper.Map(certs.Certificates, certificateToOutput)}, nil
}

// RevokeCertificate revokes a certificate belonging to one of the e-mail
// addresses of the user.
func (h *Handler) RevokeCertificate(ctx context.Context, req *portalv1.RevokeSmimeCertificateRequest) (*portalv1.RevokeSmimeCertificateResponse, error) {
	logger := logging.FromContext(ctx)
	hub := hubFromContext(ctx)

	user, err := h.userFromContext(ctx, hub)
	if err != nil {
		return nil, err
	}

	if req.GetSerial() == "" || req.GetReason() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request")
	}

	logger.Debug("requesting smime certificate revocation")
	listRes, err := h.smime.ListCertificates(ctx, &pb.ListSmimeRequest{Email: user.Email})
	if err != nil {
		hub.CaptureException(err)
		return nil, connect.NewError(connect.CodeInternal, "Error processing the request").WithCause(err)
	}

	// list certificates for all emails
	certs := listRes.Certificates
	for _, email := range user.AdditionalSmimeEmails {
		listRes, err := h.smime.ListCertificates(ctx, &pb.ListSmimeRequest{Email: email})
		if err != nil {
			hub.CaptureException(err)
			continue
		}
		certs = append(certs, listRes.Certificates...)
	}

	if !helper.Contains(helper.Map(certs, func(t *pb.ListSmimeResponse_CertificateDetails) string { return t.Serial }), req.GetSerial()) {
		logger.Warn("certificate not found", zap.String("serial", req.GetSerial()))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request")
	}
	_, err = h.smime.RevokeCertificate(ctx, &pb.RevokeSmimeRequest{Reason: "", Identifier: &pb.RevokeSmimeRequest_Serial{Serial: req.GetSerial()}})
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error requesting smime certificate revocation", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error processing the request").WithCause(err)
	}
	return &portalv1.RevokeSmimeCertificateResponse{}, nil
}

// IssueCertificate handles a provided CSR. The validity of the CSR is checked
// and passed to the CA in combination with the basic user information
// extracted from the token. The server uses its own configuration, so the
// profile and the lifetime of the certificate can not be modified.
func (h *Handler) IssueCertificate(ctx context.Context, req *portalv1.IssueSmimeCertificateRequest) (*portalv1.IssueSmimeCertificateResponse, error) {
	logger := logging.FromContext(ctx)
	hub := hubFromContext(ctx)

	user, err := h.userFromContext(ctx, hub)
	if err != nil {
		return nil, err
	}

	if user.Student && h.rejectStudents {
		logger.Warn("rejecting student", zap.String("email", user.Email))
		return nil, connect.NewError(connect.CodePermissionDenied, "Students are not allowed to request smime certificates")
	}

	if req.GetCsr() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request")
	}

	block, _ := pem.Decode([]byte(req.GetCsr()))
	if block == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request. CSR has invalid format.")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error while parsing csr", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request. CSR has invalid format.").WithCause(err)
	}

	// Validate the CSR
	if err := csr.CheckSignature(); err != nil {
		hub.CaptureException(err)
		logger.Error("error while parsing csr", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid request. CSR has invalid signature.").WithCause(err)
	}

	// check if the requested email belongs to the user
	requestedEmail := user.Email
	emailSubjects := helper.Where(csr.Subject.Names, func(a pkix.AttributeTypeAndValue) bool { return a.Type.String() == "1.2.840.113549.1.9.1" })
	if len(emailSubjects) > 0 {
		if email, ok := emailSubjects[0].Value.(string); ok {
			requestedEmail = email
		}
	}
	if requestedEmail != user.Email && !helper.Contains(user.AdditionalSmimeEmails, requestedEmail) {
		return nil, connect.NewError(connect.CodePermissionDenied, "You are not authorized to use this email.")
	}

	logger.Info("Issuing new smime certificate")
	cert, err := h.smime.IssueCertificate(ctx, &pb.IssueSmimeRequest{
		Csr:        req.GetCsr(),
		Email:      requestedEmail,
		FirstName:  user.FirstName,
		LastName:   user.LastName,
		MiddleName: user.MiddleName,
		CommonName: user.CommonName,
		Student:    user.Student,
	})
	if err != nil {
		hub.CaptureException(err)
		logger.Error("error requesting smime certificate", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Handling CSR failed").WithCause(err)
	}
	return &portalv1.IssueSmimeCertificateResponse{Certificate: cert.Certificate}, nil
}

// certificateToOutput converts a certificate of the internal PKI service to
// the representation of the public API.
func certificateToOutput(cert *pb.ListSmimeResponse_CertificateDetails) *portalv1.SmimeCertificate {
	return &portalv1.SmimeCertificate{
		Id:      cert.GetId(),
		Status:  cert.GetStatus(),
		Serial:  cert.GetSerial(),
		Expires: cert.GetExpires(),
	}
}

// hubFromContext returns the Sentry hub of the call.
func hubFromContext(ctx context.Context) *sentry.Hub {
	if hub := sentry.GetHubFromContext(ctx); hub != nil {
		return hub
	}
	return sentry.CurrentHub().Clone()
}

// userFromContext builds the user from the claims of the token of the call
// and attaches it to the Sentry scope of the call.
func (h *Handler) userFromContext(ctx context.Context, hub *sentry.Hub) (*commonModel.User, error) {
	user, err := commonModel.UserFromContext(ctx, h.validator)
	if err != nil {
		hub.CaptureException(err)
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}
	hub.ConfigureScope(func(scope *sentry.Scope) {
		scope.SetUser(sentry.User{Email: user.Email})
	})
	return user, nil
}
