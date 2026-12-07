package portalv1_test

import (
	"strings"
	"testing"

	"buf.build/go/protovalidate"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/proto"
)

// TestValidationRules checks the rules annotated in the proto definitions of
// the public API.
func TestValidationRules(t *testing.T) {
	tests := []struct {
		name  string
		msg   proto.Message
		valid bool
	}{
		{"fqdn", &portalv1.CreateDomainRequest{Fqdn: "www.example.edu"}, true},
		{"fqdn with digits and hyphen", &portalv1.CreateDomainRequest{Fqdn: "a-1.b2.example.edu"}, true},
		{"fqdn with trailing dot", &portalv1.CreateDomainRequest{Fqdn: "example.edu."}, true},
		{"fqdn missing", &portalv1.CreateDomainRequest{}, false},
		{"fqdn without tld", &portalv1.CreateDomainRequest{Fqdn: "localhost"}, false},
		{"fqdn wildcard", &portalv1.CreateDomainRequest{Fqdn: "*.example.edu"}, false},
		{"fqdn with numeric tld", &portalv1.CreateDomainRequest{Fqdn: "10.0.0.1"}, false},
		{"fqdn with a single digit", &portalv1.CreateDomainRequest{Fqdn: "1"}, false},
		{"fqdn with special characters", &portalv1.CreateDomainRequest{Fqdn: "%:"}, false},
		{"fqdn with space", &portalv1.CreateDomainRequest{Fqdn: "www example.edu"}, false},
		{"fqdn with underscore", &portalv1.CreateDomainRequest{Fqdn: "_acme.example.edu"}, false},
		{"fqdn with empty label", &portalv1.CreateDomainRequest{Fqdn: "www..example.edu"}, false},
		{"fqdn with url", &portalv1.CreateDomainRequest{Fqdn: "https://example.edu"}, false},
		{"fqdn too long", &portalv1.CreateDomainRequest{Fqdn: strings.Repeat("a.", 130) + "edu"}, false},

		{"domain id", &portalv1.DeleteDomainRequest{Id: 1}, true},
		{"domain id missing", &portalv1.DeleteDomainRequest{}, false},
		{"domain id negative", &portalv1.ApproveDomainRequest{Id: -1}, false},
		{"transfer", &portalv1.TransferDomainRequest{Id: 1, Owner: "max@example.edu"}, true},
		{"transfer without owner", &portalv1.TransferDomainRequest{Id: 1}, false},
		{"delegation", &portalv1.AddDelegationRequest{Id: 1, User: "max@example.edu"}, true},
		{"delegation without user", &portalv1.AddDelegationRequest{Id: 1}, false},
		{"delegation with overlong user", &portalv1.AddDelegationRequest{Id: 1, User: strings.Repeat("a", 256)}, false},
		{"delete delegation", &portalv1.DeleteDelegationRequest{Id: 1, Delegation: 2}, true},
		{"delete delegation without id", &portalv1.DeleteDelegationRequest{Id: 1}, false},

		{"comment empty", &portalv1.CreateKeyRequest{}, true},
		{"comment", &portalv1.CreateKeyRequest{Comment: "Web-Server_1: www.example.edu Größe ÄÖÜ"}, true},
		{"comment with markup", &portalv1.CreateKeyRequest{Comment: "<b>"}, false},
		{"comment with newline", &portalv1.CreateKeyRequest{Comment: "a\nb"}, false},
		{"comment too long", &portalv1.CreateKeyRequest{Comment: strings.Repeat("a", 256)}, false},
		{"key id missing", &portalv1.DeleteKeyRequest{}, false},

		{"active certificates without domain", &portalv1.ListActiveSslCertificatesRequest{}, false},
		{"revoke", &portalv1.RevokeSslCertificateRequest{Serial: "01", Reason: "unused"}, true},
		{"revoke without reason", &portalv1.RevokeSslCertificateRequest{Serial: "01"}, false},
		{"revoke without serial", &portalv1.RevokeSslCertificateRequest{Reason: "unused"}, false},
		{"issue without csr", &portalv1.IssueSslCertificateRequest{}, false},
		{"request without csr", &portalv1.RequestSslCertificateRequest{}, false},
		{"collect without transaction", &portalv1.CollectSslCertificateRequest{}, false},
		{"collect", &portalv1.CollectSslCertificateRequest{TransactionId: "abc"}, true},

		{"smime list default address", &portalv1.ListSmimeCertificatesRequest{}, true},
		{"smime list", &portalv1.ListSmimeCertificatesRequest{Email: "max@example.edu"}, true},
		{"smime list invalid address", &portalv1.ListSmimeCertificatesRequest{Email: "max"}, false},
		{"smime revoke without reason", &portalv1.RevokeSmimeCertificateRequest{Serial: "01"}, false},
		{"smime issue without csr", &portalv1.IssueSmimeCertificateRequest{}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := protovalidate.Validate(test.msg)
			if test.valid {
				assert.NoError(t, err)
			} else {
				var violations *protovalidate.ValidationError
				assert.ErrorAs(t, err, &violations)
			}
		})
	}
}
