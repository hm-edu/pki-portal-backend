package domains

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/golang-jwt/jwt/v5"
	"github.com/hm-edu/domain-rest-interface/ent"
	"github.com/hm-edu/domain-rest-interface/ent/enttest"
	"github.com/hm-edu/domain-rest-interface/pkg/database"
	"github.com/hm-edu/domain-rest-interface/pkg/store"
	pb "github.com/hm-edu/portal-apis"
	"github.com/hm-edu/portal-common/auth"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/helper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	// Importing the go-sqlite3 is required to create a sqlite3 database.
	_ "github.com/mattn/go-sqlite3"
)

type MockPkiService struct {
}

func (s *MockPkiService) RevokeCertificate(context.Context, *pb.RevokeSslRequest) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

func (s *MockPkiService) IssueCertificate(context.Context, *pb.IssueSslRequest) (*pb.IssueSslResponse, error) {
	return &pb.IssueSslResponse{}, nil
}

func (s *MockPkiService) ListCertificates(context.Context, *pb.ListSslRequest) (*pb.ListSslResponse, error) {
	return &pb.ListSslResponse{}, nil
}

func (s *MockPkiService) CertificateDetails(context.Context, *pb.CertificateDetailsRequest) (*pb.SslCertificateDetails, error) {
	return &pb.SslCertificateDetails{}, nil
}

func (s *MockPkiService) CollectCertificate(context.Context, *pb.CollectSslRequest) (*pb.IssueSslResponse, error) {
	return &pb.IssueSslResponse{}, nil
}

// setup creates a handler working on an empty in-memory database.
func setup(t *testing.T, admins ...string) (*Handler, *store.DomainStore, *ent.Client) {
	t.Helper()
	client := enttest.Open(t, "sqlite3", "file:db?mode=memory&cache=shared&_fk=1")
	t.Cleanup(func() { _ = client.Close() })
	database.DB.Internal, _, _ = sqlmock.New()
	st := store.NewDomainStore(client)
	if admins == nil {
		admins = []string{}
	}
	return NewHandler(st, &MockPkiService{}, admins), st, client
}

// seed creates the domains used by the permission tests.
func seed(st *store.DomainStore) {
	_, _ = st.Create(context.Background(), &ent.Domain{Fqdn: "bar.example.com", Owner: "test", Approved: false})
	_, _ = st.Create(context.Background(), &ent.Domain{Fqdn: "foo.example.com", Owner: "test", Approved: true})
	_, _ = st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "max", Approved: true})
	_, _ = st.Create(context.Background(), &ent.Domain{Fqdn: "test.bar.example.com", Owner: "max", Approved: true})
	_, _ = st.Create(context.Background(), &ent.Domain{Fqdn: "test.example.com", Owner: "max", Approved: true})
}

// as returns the context of a call authenticated as the given e-mail address.
func as(email string) context.Context {
	return auth.NewContext(context.Background(), jwt.MapClaims{"email": email})
}

func assertDomain(t *testing.T, expected, actual *portalv1.Domain) {
	t.Helper()
	assert.Truef(t, proto.Equal(expected, actual), "expected %v, got %v", expected, actual)
}

func assertCode(t *testing.T, code connect.Code, err error) {
	t.Helper()
	if assert.Error(t, err) {
		assert.Equal(t, code, connect.CodeOf(err))
	}
}

func TestCreateDomainsWithoutToken(t *testing.T) {
	h, _, _ := setup(t)

	_, err := h.CreateDomain(context.Background(), &portalv1.CreateDomainRequest{Fqdn: "example.com"})
	assertCode(t, connect.CodeInvalidArgument, err)
}

func TestSimplePermssions(t *testing.T) {
	h, st, _ := setup(t)

	_, _ = st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: false})

	domains, err := h.enumerateDomains(context.Background(), "test", zap.L())
	assert.NoError(t, err)
	require.Len(t, domains, 1)
	assertDomain(t, &portalv1.Domain{Fqdn: "example.com", Id: 1, Owner: "test", Approved: false, Permissions: &portalv1.DomainPermissions{CanDelete: true}}, domains[0])
}

func TestDeletePermissions(t *testing.T) {

	tc := []struct {
		ID      int32
		User    string
		Success bool
	}{{ID: 3, User: "max", Success: true},
		{ID: 4, User: "max", Success: true},
		{ID: 3, User: "test", Success: false},
		{ID: 4, User: "test", Success: false},
		{ID: 5, User: "test", Success: false},
		{ID: 1, User: "max", Success: true},
		{ID: 2, User: "test", Success: false}}

	for _, c := range tc {

		t.Run(fmt.Sprintf("%v_%v", c.ID, c.User), func(t *testing.T) {
			h, st, _ := setup(t)
			seed(st)

			_, err := h.DeleteDomain(as(c.User), &portalv1.DeleteDomainRequest{Id: c.ID})
			if c.Success {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestListHandlerAdmin(t *testing.T) {
	h, st, _ := setup(t, "test")
	seed(st)

	resp, err := h.ListDomains(as("test"), &portalv1.ListDomainsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Domains, 5)
	assert.True(t, resp.Domains[3].Permissions.CanDelete)
}

func TestListHandler(t *testing.T) {
	h, st, _ := setup(t)
	seed(st)

	resp, err := h.ListDomains(as("test"), &portalv1.ListDomainsRequest{})
	require.NoError(t, err)
	assert.Len(t, resp.Domains, 2)
}

func TestCreateDomainsFqdns(t *testing.T) {
	h, _, client := setup(t)

	for _, fqdn := range []string{"", "1", "%:"} {
		t.Run(fmt.Sprintf("TestCreateDomains %q", fqdn), func(t *testing.T) {
			_, err := h.CreateDomain(as("test"), &portalv1.CreateDomainRequest{Fqdn: fqdn})
			assertCode(t, connect.CodeInvalidArgument, err)
		})
	}
	assert.Len(t, client.Domain.Query().AllX(context.Background()), 0)
}

func TestCreateDomainsWithToken(t *testing.T) {
	h, _, _ := setup(t)

	resp, err := h.CreateDomain(as("test"), &portalv1.CreateDomainRequest{Fqdn: "example.com"})
	require.NoError(t, err)
	assertDomain(t, &portalv1.Domain{Id: 1, Fqdn: "example.com", Owner: "test", Permissions: &portalv1.DomainPermissions{CanDelete: true}}, resp.Domain)
}

func TestCreateDomainsTwice(t *testing.T) {
	h, _, _ := setup(t)

	_, err := h.CreateDomain(as("test"), &portalv1.CreateDomainRequest{Fqdn: "example.com"})
	require.NoError(t, err)

	_, err = h.CreateDomain(as("test"), &portalv1.CreateDomainRequest{Fqdn: "example.com"})
	assertCode(t, connect.CodeAlreadyExists, err)
	assert.ErrorContains(t, err, "Domain already exists")
}

func TestCreateDomainsAutoApproveAdmin(t *testing.T) {
	h, _, _ := setup(t, "test")

	resp, err := h.CreateDomain(as("test"), &portalv1.CreateDomainRequest{Fqdn: "foo.example.com"})
	require.NoError(t, err)
	assertDomain(t, &portalv1.Domain{Id: 1, Fqdn: "foo.example.com", Owner: "test", Approved: true, Permissions: &portalv1.DomainPermissions{CanDelete: true, CanTransfer: true, CanDelegate: true}}, resp.Domain)
}

func TestCreateDomainsAutoApprove(t *testing.T) {
	h, st, _ := setup(t)
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)

	resp, err := h.CreateDomain(as("test"), &portalv1.CreateDomainRequest{Fqdn: "foo.example.com"})
	require.NoError(t, err)
	assertDomain(t, &portalv1.Domain{Id: 2, Fqdn: "foo.example.com", Owner: "test", Approved: true, Permissions: &portalv1.DomainPermissions{CanDelete: true, CanTransfer: true, CanDelegate: true}}, resp.Domain)
}

func TestCreateDomainsNoAutoApproveOtherUser(t *testing.T) {
	h, st, _ := setup(t)
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)

	resp, err := h.CreateDomain(as("max"), &portalv1.CreateDomainRequest{Fqdn: "foo.example.com"})
	require.NoError(t, err)
	assertDomain(t, &portalv1.Domain{Id: 2, Fqdn: "foo.example.com", Owner: "max", Permissions: &portalv1.DomainPermissions{CanDelete: true}}, resp.Domain)
}

func TestCreateDomainsNoAutoApproveOtherUserChild(t *testing.T) {
	h, st, _ := setup(t)
	// Prepare root zone
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)

	resp, err := h.CreateDomain(as("max"), &portalv1.CreateDomainRequest{Fqdn: "foo.example.com"})
	require.NoError(t, err)
	assertDomain(t, &portalv1.Domain{Id: 2, Fqdn: "foo.example.com", Owner: "max", Permissions: &portalv1.DomainPermissions{CanDelete: true}}, resp.Domain)

	resp, err = h.CreateDomain(as("test"), &portalv1.CreateDomainRequest{Fqdn: "mail.foo.example.com"})
	require.NoError(t, err)
	assertDomain(t, &portalv1.Domain{Id: 3, Fqdn: "mail.foo.example.com", Owner: "test", Approved: true, Permissions: &portalv1.DomainPermissions{CanDelete: true, CanTransfer: true, CanDelegate: true}}, resp.Domain)

	resp, err = h.CreateDomain(as("max"), &portalv1.CreateDomainRequest{Fqdn: "2.mail.foo.example.com"})
	require.NoError(t, err)
	assertDomain(t, &portalv1.Domain{Id: 4, Fqdn: "2.mail.foo.example.com", Owner: "max", Permissions: &portalv1.DomainPermissions{CanDelete: true}}, resp.Domain)

	list, err := st.ListDomains(context.Background(), "test", false, false)
	assert.NoError(t, err)
	assert.Len(t, list, 4)
	assert.False(t, helper.First(list, func(d *ent.Domain) bool { return d.Fqdn == "foo.example.com" }).Approved)
	assert.False(t, helper.First(list, func(d *ent.Domain) bool { return d.Fqdn == "2.mail.foo.example.com" }).Approved)

	list, err = st.ListDomains(context.Background(), "max", false, false)
	assert.NoError(t, err)
	assert.Len(t, list, 2)
	assert.False(t, helper.First(list, func(d *ent.Domain) bool { return d.Fqdn == "foo.example.com" }).Approved)
	assert.False(t, helper.First(list, func(d *ent.Domain) bool { return d.Fqdn == "2.mail.foo.example.com" }).Approved)
}

func TestApproveDomainsNotAllowed(t *testing.T) {
	h, st, _ := setup(t)
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)

	_, _ = h.CreateDomain(as("max"), &portalv1.CreateDomainRequest{Fqdn: "foo.example.com"})
	_, _ = h.CreateDomain(as("max"), &portalv1.CreateDomainRequest{Fqdn: "2.mail.foo.example.com"})

	for i := int32(1); i <= 4; i++ {
		t.Run(fmt.Sprintf("Approve %d", i), func(t *testing.T) {
			_, err := h.ApproveDomain(as("max"), &portalv1.ApproveDomainRequest{Id: i})
			assert.Error(t, err)
		})
	}
}

func TestApproveMissingId(t *testing.T) {
	h, st, _ := setup(t)
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)

	_, err = h.ApproveDomain(as("test"), &portalv1.ApproveDomainRequest{})
	assertCode(t, connect.CodeNotFound, err)
}

func TestApproveDomainsAllowed(t *testing.T) {
	h, st, _ := setup(t)
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)

	_, _ = h.CreateDomain(as("max"), &portalv1.CreateDomainRequest{Fqdn: "foo.example.com"})
	_, _ = h.CreateDomain(as("test"), &portalv1.CreateDomainRequest{Fqdn: "mail.foo.example.com"})
	_, _ = h.CreateDomain(as("max"), &portalv1.CreateDomainRequest{Fqdn: "2.mail.foo.example.com"})

	t.Run(fmt.Sprintf("Approve %d", 2), func(t *testing.T) {
		resp, err := h.ApproveDomain(as("test"), &portalv1.ApproveDomainRequest{Id: 2})
		require.NoError(t, err)
		assert.True(t, resp.Domain.Approved)
	})
	t.Run(fmt.Sprintf("Approve %d", 4), func(t *testing.T) {
		resp, err := h.ApproveDomain(as("max"), &portalv1.ApproveDomainRequest{Id: 4})
		require.NoError(t, err)
		assert.True(t, resp.Domain.Approved)
	})
}

func TestAddDelegationNormalizesUser(t *testing.T) {
	h, st, _ := setup(t)
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)

	// The JWT e-mail is normalized as well, so " Test " is recognized as the owner.
	resp, err := h.AddDelegation(as(" Test "), &portalv1.AddDelegationRequest{Id: 1, User: "  Max.Mustermann@HM.EDU "})
	require.NoError(t, err)
	assertDomain(t, &portalv1.Domain{
		Id: 1, Fqdn: "example.com", Owner: "test", Approved: true,
		Delegations: []*portalv1.Delegation{{Id: 1, User: "max.mustermann@hm.edu"}},
		Permissions: &portalv1.DomainPermissions{},
	}, resp.Domain)

	// The same address in another spelling is a duplicate.
	_, err = h.AddDelegation(as("test"), &portalv1.AddDelegationRequest{Id: 1, User: "max.mustermann@hm.edu"})
	assertCode(t, connect.CodeAlreadyExists, err)
	assert.ErrorContains(t, err, "Delegation already exists")

	// Delegating to the owner is rejected regardless of case.
	_, err = h.AddDelegation(as("test"), &portalv1.AddDelegationRequest{Id: 1, User: "TEST"})
	assertCode(t, connect.CodeAlreadyExists, err)
	assert.ErrorContains(t, err, "Delegation already exists")

	// Whitespace only is stripped to an empty string and fails validation.
	_, err = h.AddDelegation(as("test"), &portalv1.AddDelegationRequest{Id: 1, User: "   "})
	assertCode(t, connect.CodeInvalidArgument, err)

	// The delegate is found no matter how the identity provider spells the address.
	domains, err := st.ListDomains(context.Background(), "MAX.Mustermann@hm.edu", true, false)
	assert.NoError(t, err)
	assert.Len(t, domains, 1)
}

func TestDeleteDelegation(t *testing.T) {
	h, st, _ := setup(t)
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)
	_, err = h.AddDelegation(as("test"), &portalv1.AddDelegationRequest{Id: 1, User: "max"})
	require.NoError(t, err)

	_, err = h.DeleteDelegation(as("test"), &portalv1.DeleteDelegationRequest{Id: 1, Delegation: 2})
	assertCode(t, connect.CodeNotFound, err)

	resp, err := h.DeleteDelegation(as("test"), &portalv1.DeleteDelegationRequest{Id: 1, Delegation: 1})
	require.NoError(t, err)
	assert.Empty(t, resp.Domain.Delegations)
}

func TestTransferDomainNormalizesOwner(t *testing.T) {
	h, st, _ := setup(t)
	_, err := st.Create(context.Background(), &ent.Domain{Fqdn: "example.com", Owner: "test", Approved: true})
	require.NoError(t, err)

	resp, err := h.TransferDomain(as("test"), &portalv1.TransferDomainRequest{Id: 1, Owner: " New.Owner@HM.EDU "})
	require.NoError(t, err)
	assert.Equal(t, "new.owner@hm.edu", resp.Domain.Owner)

	domains, err := st.ListDomains(context.Background(), "new.owner@hm.edu", true, false)
	assert.NoError(t, err)
	assert.Len(t, domains, 1)
}
