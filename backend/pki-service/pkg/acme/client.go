package acme

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	legoacme "github.com/go-acme/lego/v5/acme"
	"github.com/go-acme/lego/v5/certcrypto"
	"github.com/go-acme/lego/v5/certificate"
	"github.com/go-acme/lego/v5/challenge/dns01"
	"github.com/go-acme/lego/v5/lego"
	legolog "github.com/go-acme/lego/v5/log"
	"github.com/go-acme/lego/v5/registration"
	"go.uber.org/zap"
)

// account implements the registration.User interface of lego.
type account struct {
	email        string
	registration *legoacme.ExtendedAccount
	key          crypto.Signer
}

func (a *account) GetEmail() string                           { return a.email }
func (a *account) GetRegistration() *legoacme.ExtendedAccount { return a.registration }
func (a *account) GetPrivateKey() crypto.Signer               { return a.key }

// Client wraps a lego ACME client that validates domains using DNS-01
// challenges published via RFC2136/TSIG. The ACME session (account key and
// registration) is created once and reused for all requests.
type Client struct {
	lego   *lego.Client
	dns    *DNSConfig
	logger *zap.Logger
}

// NewClient creates a new ACME client. The account key is loaded from
// keyPath; if the file does not exist, a new key is generated, stored there
// and a new ACME account is registered.
//
// Account keys that are not ECDSA P-384 keys are replaced: the key of the
// existing account is changed at the CA (RFC 8555, section 7.3.5), so the
// account itself, and thereby the ability to revoke its certificates, is
// kept. See rollover for the details.
func NewClient(ctx context.Context, email, directory, keyPath string, dnsCfg *DNSConfig, logger *zap.Logger) (*Client, error) {
	return newClient(ctx, &session{email: email, directory: directory, dns: dnsCfg, logger: logger}, keyPath)
}

func newClient(ctx context.Context, s *session, keyPath string) (*Client, error) {
	email, directory, dnsCfg, logger := s.email, s.directory, s.dns, s.logger
	if email == "" {
		return nil, errors.New("no ACME account email configured")
	}
	legolog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))
	// Use the public DNS view for propagation checks and authoritative
	// nameserver discovery, see recursiveNameservers.
	dns01.SetDefaultClient(dns01.NewClient(&dns01.Options{
		RecursiveNameservers: recursiveNameservers,
	}))

	key, created, err := loadOrCreateKey(keyPath)
	if err != nil {
		return nil, err
	}
	pending := loadPendingKey(keyPath, logger)
	client, acc, err := s.open(ctx, key, false)
	if err != nil && pending != nil {
		// A former key rollover was interrupted after the CA accepted the new
		// key, but before the key was put in place.
		var pendingErr error
		if client, acc, pendingErr = s.open(ctx, pending, false); pendingErr == nil {
			logger.Info("Completing interrupted rollover of the ACME account key")
			if err := promotePendingKey(keyPath); err != nil {
				return nil, err
			}
			key, pending, err = pending, nil, nil
		} else {
			// Registering a new account for the old key would orphan the
			// existing account for good, if it just is not reachable now.
			return nil, fmt.Errorf("resolving ACME account during key rollover: %w", errors.Join(err, pendingErr))
		}
	}
	if err != nil {
		if !created {
			logger.Warn("ACME account not found for existing key, registering new account", zap.Error(err))
		}
		if client, acc, err = s.open(ctx, key, true); err != nil {
			return nil, fmt.Errorf("registering ACME account: %w", err)
		}
	}

	switch {
	case !isPreferredKey(key):
		// The service is fully working with the old key, so a failed rollover
		// is not fatal. It is tried again on the next start.
		if rolled, err := s.rollover(ctx, client, acc, keyPath, pending); err != nil {
			logger.Error("Rollover of the ACME account key failed, keeping the old key", zap.Error(err))
		} else {
			client = rolled
		}
	case pending != nil:
		logger.Warn("Removing left over pending ACME account key")
		if err := os.Remove(pendingKeyPath(keyPath)); err != nil {
			return nil, fmt.Errorf("removing pending ACME account key: %w", err)
		}
	}
	logger.Info("ACME account ready", zap.String("email", email), zap.String("directory", directory))

	return &Client{lego: client, dns: dnsCfg, logger: logger}, nil
}

// session holds the settings shared by all ACME clients created while
// setting up the account.
type session struct {
	email     string
	directory string
	dns       *DNSConfig
	logger    *zap.Logger
	// httpClient replaces the default HTTP client of lego, if set.
	httpClient *http.Client
}

// open creates an ACME client using the given account key and looks up the
// account of the key. If register is set, a new account is registered
// instead.
func (s *session) open(ctx context.Context, key crypto.Signer, register bool) (*lego.Client, *account, error) {
	acc := &account{email: s.email, key: key}
	cfg := lego.NewConfig(acc)
	cfg.CADirURL = s.directory
	if s.httpClient != nil {
		cfg.HTTPClient = s.httpClient
	}
	client, err := lego.NewClient(cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("creating ACME client: %w", err)
	}
	if err := client.Challenge.SetDNS01Provider(NewDNSProvider(s.dns, s.logger), dns01.DisableAuthoritativeNssPropagationRequirement()); err != nil {
		return nil, nil, fmt.Errorf("setting DNS-01 provider: %w", err)
	}
	if register {
		acc.registration, err = client.Registration.Register(ctx, registration.RegisterOptions{TermsOfServiceAgreed: true})
	} else {
		acc.registration, err = client.Registration.ResolveAccountByKey(ctx)
	}
	if err != nil {
		return nil, nil, err
	}
	return client, acc, nil
}

// rollover replaces the key of the account by a new ECDSA P-384 key and
// returns the client to use from now on.
//
// The new key is stored next to the current one before the CA is asked to
// change the key, and it only replaces the current key once the CA accepted
// it. So a usable key is on disk at any time: if the service is stopped in
// between, NewClient either repeats the rollover with the stored new key or,
// if the CA already switched to it, just puts it in place.
func (s *session) rollover(ctx context.Context, client *lego.Client, acc *account, keyPath string, pending crypto.Signer) (*lego.Client, error) {
	newKey := pending
	if newKey == nil {
		var err error
		if newKey, err = createKey(pendingKeyPath(keyPath)); err != nil {
			return nil, err
		}
	}
	s.logger.Info("Changing the ACME account key to an ECDSA P-384 key")
	if err := client.Registration.KeyRollover(ctx, newKey); err != nil {
		// The CA may have changed the key although the call failed (e.g. a
		// lost response). The account tells which key is the valid one.
		verified, _, verifyErr := s.open(ctx, newKey, false)
		if verifyErr != nil {
			return nil, err
		}
		s.logger.Warn("Changing the ACME account key reported an error, but the new key is in place", zap.Error(err))
		client = verified
	} else {
		acc.key = newKey
	}
	if err := promotePendingKey(keyPath); err != nil {
		return nil, err
	}
	s.logger.Info("ACME account key changed")
	return client, nil
}

// Covers reports whether all given domains can be validated with the
// configured DNS zones.
func (c *Client) Covers(domains []string) bool {
	return c.dns.Covers(domains)
}

// ObtainForCSR requests a certificate for the given CSR. The returned bytes
// contain the full PEM encoded chain (leaf first).
func (c *Client) ObtainForCSR(ctx context.Context, csr *x509.CertificateRequest) ([]byte, error) {
	res, err := c.lego.Certificate.ObtainForCSR(ctx, certificate.ObtainForCSRRequest{
		CSR:    csr,
		Bundle: true,
	})
	if err != nil {
		return nil, err
	}
	return res.Certificate, nil
}

// Revoke revokes the given PEM encoded certificate. Revoking an already
// revoked certificate is not treated as an error.
func (c *Client) Revoke(ctx context.Context, certPEM []byte) error {
	err := c.lego.Certificate.Revoke(ctx, certPEM)
	if err == nil {
		return nil
	}
	var problem *legoacme.ProblemDetails
	if errors.As(err, &problem) && problem.Type == legoacme.AlreadyRevokedErrorType {
		c.logger.Info("Certificate was already revoked")
		return nil
	}
	return err
}

// loadOrCreateKey loads the ACME account key from the given path or creates
// a new one if the file does not exist. It reports whether a new key was
// created.
func loadOrCreateKey(path string) (crypto.Signer, bool, error) {
	if path == "" {
		return nil, false, errors.New("no ACME account key path configured")
	}
	key, err := loadKey(path)
	if err != nil {
		return nil, false, err
	}
	if key != nil {
		return key, false, nil
	}
	key, err = createKey(path)
	if err != nil {
		return nil, false, err
	}
	return key, true, nil
}

// loadKey loads the PEM encoded key stored at path. It returns nil if the
// file does not exist.
func loadKey(path string) (crypto.Signer, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is provided by the operator
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading ACME account key %s: %w", path, err)
	}
	key, err := certcrypto.ParsePEMPrivateKey(data)
	if err != nil {
		return nil, fmt.Errorf("parsing ACME account key %s: %w", path, err)
	}
	return key, nil
}

// createKey creates a new ECDSA P-384 key and stores it at path. The key is
// written to disk completely before it is used, as a lost account key locks
// the service out of its ACME account.
func createKey(path string) (crypto.Signer, error) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- path is provided by the operator
	if err != nil {
		return nil, fmt.Errorf("storing ACME account key %s: %w", path, err)
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, fmt.Errorf("storing ACME account key %s: %w", path, err)
	}
	return key, nil
}

// isPreferredKey reports whether key is an ECDSA P-384 key.
func isPreferredKey(key crypto.Signer) bool {
	ecKey, ok := key.(*ecdsa.PrivateKey)
	return ok && ecKey.Curve == elliptic.P384()
}

// pendingKeyPath returns the path of the key an account is about to be
// changed to, see rollover.
func pendingKeyPath(keyPath string) string {
	return keyPath + ".new"
}

// loadPendingKey loads the key left behind by an interrupted rollover, if
// there is any. An unreadable key is ignored: the CA is only asked to change
// the key after the new key was written completely, so such a key was never
// in use.
func loadPendingKey(keyPath string, logger *zap.Logger) crypto.Signer {
	key, err := loadKey(pendingKeyPath(keyPath))
	if err != nil {
		logger.Warn("Ignoring unreadable pending ACME account key", zap.Error(err))
		return nil
	}
	return key
}

// promotePendingKey makes the pending key the account key.
func promotePendingKey(keyPath string) error {
	if err := os.Rename(pendingKeyPath(keyPath), keyPath); err != nil {
		return fmt.Errorf("replacing ACME account key %s: %w", keyPath, err)
	}
	return nil
}
