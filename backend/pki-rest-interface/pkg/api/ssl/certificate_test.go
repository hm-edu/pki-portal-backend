package ssl

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/golang-jwt/jwt/v5"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-common/auth"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/portalapisconnect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDomains grants the permission for a fixed set of domains.
type fakeDomains struct {
	portalapisconnect.DomainServiceClient
	owned []string
}

func (f fakeDomains) CheckPermission(_ context.Context, req *pb.CheckPermissionRequest) (*pb.CheckPermissionResponse, error) {
	resp := &pb.CheckPermissionResponse{}
	for _, domain := range req.GetDomains() {
		resp.Permissions = append(resp.Permissions, &pb.Permission{Domain: domain, Granted: slices.Contains(f.owned, domain)})
	}
	return resp, nil
}

// fakeSSL records the issue requests and replies with canned responses.
type fakeSSL struct {
	portalapisconnect.SSLServiceClient
	issued     []*pb.IssueSslRequest
	issue      *pb.IssueSslResponse
	collect    *pb.IssueSslResponse
	collectErr error
}

func (f *fakeSSL) IssueCertificate(_ context.Context, req *pb.IssueSslRequest) (*pb.IssueSslResponse, error) {
	f.issued = append(f.issued, req)
	return f.issue, nil
}

func (f *fakeSSL) CollectCertificate(context.Context, *pb.CollectSslRequest) (*pb.IssueSslResponse, error) {
	return f.collect, f.collectErr
}

func userContext(t *testing.T) context.Context {
	t.Helper()
	return auth.NewContext(t.Context(), jwt.MapClaims{"email": "max@example.edu"})
}

func newCSR(t *testing.T, names ...string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: names[0]},
		DNSNames: names,
	}, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

func newCertificate(t *testing.T, names ...string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestRequestCertificate(t *testing.T) {
	domains := fakeDomains{owned: []string{"a.example.edu", "b.example.edu"}}

	t.Run("pending", func(t *testing.T) {
		ssl := &fakeSSL{issue: &pb.IssueSslResponse{TransactionId: "tx"}}
		resp, err := NewHandler(domains, ssl).RequestCertificate(userContext(t), &portalv1.RequestSslCertificateRequest{Csr: newCSR(t, "a.example.edu", "b.example.edu")})
		require.NoError(t, err)
		assert.Equal(t, "tx", resp.GetTransactionId())
		assert.Empty(t, resp.GetCertificate())

		require.Len(t, ssl.issued, 1)
		assert.False(t, ssl.issued[0].GetWaitForIssue())
		assert.Equal(t, "max@example.edu", ssl.issued[0].GetIssuer())
		assert.Subset(t, ssl.issued[0].GetSubjectAlternativeNames(), []string{"a.example.edu", "b.example.edu"})
	})
	t.Run("issued right away", func(t *testing.T) {
		ssl := &fakeSSL{issue: &pb.IssueSslResponse{Certificate: "cert"}}
		resp, err := NewHandler(domains, ssl).RequestCertificate(userContext(t), &portalv1.RequestSslCertificateRequest{Csr: newCSR(t, "a.example.edu")})
		require.NoError(t, err)
		assert.Equal(t, "cert", resp.GetCertificate())
		assert.Empty(t, resp.GetTransactionId())
	})
	t.Run("missing permission", func(t *testing.T) {
		ssl := &fakeSSL{}
		_, err := NewHandler(domains, ssl).RequestCertificate(userContext(t), &portalv1.RequestSslCertificateRequest{Csr: newCSR(t, "a.example.edu", "c.example.edu")})
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		assert.Empty(t, ssl.issued)
	})
	t.Run("invalid csr", func(t *testing.T) {
		_, err := NewHandler(domains, &fakeSSL{}).RequestCertificate(userContext(t), &portalv1.RequestSslCertificateRequest{Csr: "invalid"})
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})
	t.Run("unauthenticated", func(t *testing.T) {
		_, err := NewHandler(domains, &fakeSSL{}).RequestCertificate(t.Context(), &portalv1.RequestSslCertificateRequest{Csr: newCSR(t, "a.example.edu")})
		assert.Error(t, err)
	})
}

func TestIssueCertificateWaits(t *testing.T) {
	ssl := &fakeSSL{issue: &pb.IssueSslResponse{Certificate: "cert"}}
	resp, err := NewHandler(fakeDomains{owned: []string{"a.example.edu"}}, ssl).IssueCertificate(userContext(t), &portalv1.IssueSslCertificateRequest{Csr: newCSR(t, "a.example.edu")})
	require.NoError(t, err)
	assert.Equal(t, "cert", resp.GetCertificate())
	require.Len(t, ssl.issued, 1)
	assert.True(t, ssl.issued[0].GetWaitForIssue())
}

func TestCollectCertificate(t *testing.T) {
	domains := fakeDomains{owned: []string{"a.example.edu"}}
	collect := func(t *testing.T, ssl *fakeSSL) (*portalv1.CollectSslCertificateResponse, error) {
		return NewHandler(domains, ssl).CollectCertificate(userContext(t), &portalv1.CollectSslCertificateRequest{TransactionId: "tx"})
	}

	t.Run("pending", func(t *testing.T) {
		resp, err := collect(t, &fakeSSL{collect: &pb.IssueSslResponse{TransactionId: "tx"}})
		require.NoError(t, err)
		assert.Empty(t, resp.GetCertificate())
	})
	t.Run("issued", func(t *testing.T) {
		cert := newCertificate(t, "a.example.edu")
		resp, err := collect(t, &fakeSSL{collect: &pb.IssueSslResponse{Certificate: cert}})
		require.NoError(t, err)
		assert.Equal(t, cert, resp.GetCertificate())
	})
	t.Run("certificate of somebody else", func(t *testing.T) {
		_, err := collect(t, &fakeSSL{collect: &pb.IssueSslResponse{Certificate: newCertificate(t, "a.example.edu", "c.example.edu")}})
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	})
	t.Run("unknown transaction", func(t *testing.T) {
		_, err := collect(t, &fakeSSL{collectErr: connect.NewError(connect.CodeNotFound, "Certificate not found")})
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	})
	t.Run("transient failure", func(t *testing.T) {
		_, err := collect(t, &fakeSSL{collectErr: connect.NewError(connect.CodeUnavailable, "Collecting certificate failed")})
		assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	})
	t.Run("other failure", func(t *testing.T) {
		_, err := collect(t, &fakeSSL{collectErr: connect.NewError(connect.CodeDataLoss, "broken")})
		assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	})
	t.Run("no transaction", func(t *testing.T) {
		_, err := NewHandler(domains, &fakeSSL{}).CollectCertificate(userContext(t), &portalv1.CollectSslCertificateRequest{})
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})
}
