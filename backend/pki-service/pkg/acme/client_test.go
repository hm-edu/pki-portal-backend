package acme

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// fakeCA is a minimal ACME server that only knows about accounts: looking
// them up by key, registering them and changing their key.
type fakeCA struct {
	t      *testing.T
	server *httptest.Server

	mu sync.Mutex
	// accounts maps the thumbprint of the account key to the account URL.
	accounts map[string]string
	// keys maps the account URL to the current account key.
	keys map[string]*jose.JSONWebKey
	// keyChanges counts the accepted key changes.
	keyChanges int
	// failKeyChange makes key changes fail, optionally after applying them
	// (like a response that got lost).
	failKeyChange  bool
	applyKeyChange bool
}

var joseAlgorithms = []jose.SignatureAlgorithm{jose.ES256, jose.ES384, jose.RS256}

func newFakeCA(t *testing.T) *fakeCA {
	t.Helper()
	ca := &fakeCA{t: t, accounts: map[string]string{}, keys: map[string]*jose.JSONWebKey{}, applyKeyChange: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/dir", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"newNonce":   ca.server.URL + "/nonce",
			"newAccount": ca.server.URL + "/new-acct",
			"newOrder":   ca.server.URL + "/new-order",
			"keyChange":  ca.server.URL + "/key-change",
		})
	})
	mux.HandleFunc("/nonce", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Replay-Nonce", "nonce")
	})
	mux.HandleFunc("/new-acct", ca.newAccount)
	mux.HandleFunc("/key-change", ca.keyChange)
	ca.server = httptest.NewTLSServer(mux)
	t.Cleanup(ca.server.Close)
	return ca
}

func thumbprint(t *testing.T, key *jose.JSONWebKey) string {
	t.Helper()
	sum, err := key.Thumbprint(crypto.SHA256)
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(sum)
}

func problem(w http.ResponseWriter, status int, kind string) {
	w.Header().Set("Replay-Nonce", "nonce")
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "urn:ietf:params:acme:error:" + kind, "status": status, "detail": kind})
}

func (ca *fakeCA) newAccount(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	jws, err := jose.ParseSignedJSON(string(body), joseAlgorithms)
	require.NoError(ca.t, err)
	// Clients knowing their account refer to it instead of embedding the key.
	key := jws.Signatures[0].Protected.JSONWebKey
	if key == nil {
		ca.mu.Lock()
		key = ca.keys[jws.Signatures[0].Protected.KeyID]
		ca.mu.Unlock()
		if key == nil {
			problem(w, http.StatusBadRequest, "accountDoesNotExist")
			return
		}
	}
	payload, err := jws.Verify(key)
	if err != nil {
		problem(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req struct {
		OnlyReturnExisting bool `json:"onlyReturnExisting"`
	}
	require.NoError(ca.t, json.Unmarshal(payload, &req))

	ca.mu.Lock()
	defer ca.mu.Unlock()
	id := thumbprint(ca.t, key)
	status := http.StatusOK
	if _, ok := ca.accounts[id]; !ok {
		if req.OnlyReturnExisting {
			problem(w, http.StatusBadRequest, "accountDoesNotExist")
			return
		}
		ca.accounts[id] = ca.server.URL + "/acct/" + id
		ca.keys[ca.accounts[id]] = key
		status = http.StatusCreated
	}
	w.Header().Set("Replay-Nonce", "nonce")
	w.Header().Set("Location", ca.accounts[id])
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "valid"})
}

func (ca *fakeCA) keyChange(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	outer, err := jose.ParseSignedJSON(string(body), joseAlgorithms)
	require.NoError(ca.t, err)
	account := outer.Signatures[0].Protected.KeyID
	inner, err := jose.ParseSignedJSON(string(outer.UnsafePayloadWithoutVerification()), joseAlgorithms)
	require.NoError(ca.t, err)
	newKey := inner.Signatures[0].Protected.JSONWebKey
	require.NotNil(ca.t, newKey, "the inner request embeds the new key")
	payload, err := inner.Verify(newKey)
	require.NoError(ca.t, err, "the inner request is signed by the new key")
	var req struct {
		Account string          `json:"account"`
		OldKey  jose.JSONWebKey `json:"oldKey"`
	}
	require.NoError(ca.t, json.Unmarshal(payload, &req))
	_, err = outer.Verify(&req.OldKey)
	require.NoError(ca.t, err, "the outer request is signed by the old key")

	ca.mu.Lock()
	defer ca.mu.Unlock()
	oldID := thumbprint(ca.t, &req.OldKey)
	if ca.accounts[oldID] == "" || ca.accounts[oldID] != account || req.Account != account {
		problem(w, http.StatusForbidden, "unauthorized")
		return
	}
	if !ca.failKeyChange || ca.applyKeyChange {
		delete(ca.accounts, oldID)
		ca.accounts[thumbprint(ca.t, newKey)] = account
		ca.keys[account] = newKey
		ca.keyChanges++
	}
	if ca.failKeyChange {
		problem(w, http.StatusInternalServerError, "serverInternal")
		return
	}
	w.Header().Set("Replay-Nonce", "nonce")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "valid"})
}

// accountOf returns the account URL of the key stored at path.
func (ca *fakeCA) accountOf(path string) string {
	ca.t.Helper()
	key, err := loadKey(path)
	require.NoError(ca.t, err)
	require.NotNil(ca.t, key)
	ca.mu.Lock()
	defer ca.mu.Unlock()
	return ca.accounts[thumbprint(ca.t, &jose.JSONWebKey{Key: key.Public()})]
}

func (ca *fakeCA) newClient(keyPath string) (*Client, error) {
	return newClient(ca.t.Context(), &session{
		email:      "pki@example.edu",
		directory:  ca.server.URL + "/dir",
		dns:        &DNSConfig{},
		logger:     zap.NewNop(),
		httpClient: ca.server.Client(),
	}, keyPath)
}

// writeP256Key stores an account key as it was created by former versions.
func writeP256Key(t *testing.T, path string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600))
}

func curveOf(t *testing.T, path string) elliptic.Curve {
	t.Helper()
	key, err := loadKey(path)
	require.NoError(t, err)
	return key.(*ecdsa.PrivateKey).Curve
}

func TestNewClientCreatesP384Account(t *testing.T) {
	ca := newFakeCA(t)
	keyPath := filepath.Join(t.TempDir(), "account.pem")

	_, err := ca.newClient(keyPath)
	require.NoError(t, err)
	assert.Equal(t, elliptic.P384(), curveOf(t, keyPath))
	assert.NotEmpty(t, ca.accountOf(keyPath))
	assert.Zero(t, ca.keyChanges)

	// The account is reused on the next start.
	account := ca.accountOf(keyPath)
	_, err = ca.newClient(keyPath)
	require.NoError(t, err)
	assert.Equal(t, account, ca.accountOf(keyPath))
	assert.Len(t, ca.accounts, 1)
	assert.Zero(t, ca.keyChanges)
}

func TestNewClientRollsOverP256Key(t *testing.T) {
	ca := newFakeCA(t)
	keyPath := filepath.Join(t.TempDir(), "account.pem")
	writeP256Key(t, keyPath)

	// An existing installation: the account is registered with the old key.
	ca.failKeyChange, ca.applyKeyChange = true, false
	_, err := ca.newClient(keyPath)
	require.NoError(t, err, "a failed rollover is not fatal")
	account := ca.accountOf(keyPath)
	require.NotEmpty(t, account)
	assert.Equal(t, elliptic.P256(), curveOf(t, keyPath), "the old key is kept as long as the CA uses it")
	pendingKey, err := os.ReadFile(pendingKeyPath(keyPath)) // #nosec G304 -- test file
	require.NoError(t, err, "the new key is kept for the next attempt")

	// The next start changes the key of the very same account, using the key
	// prepared by the failed attempt.
	ca.failKeyChange = false
	client, err := ca.newClient(keyPath)
	require.NoError(t, err)
	assert.Equal(t, 1, ca.keyChanges)
	assert.Equal(t, elliptic.P384(), curveOf(t, keyPath))
	assert.Equal(t, account, ca.accountOf(keyPath))
	assert.Len(t, ca.accounts, 1)
	// The running client signs with the new key right away (the CA verifies
	// the request using the current key of the account).
	_, err = client.lego.Registration.ResolveAccountByKey(t.Context())
	require.NoError(t, err)
	assert.NoFileExists(t, pendingKeyPath(keyPath))
	newKey, err := os.ReadFile(keyPath) // #nosec G304 -- test file
	require.NoError(t, err)
	assert.Equal(t, pendingKey, newKey)

	// Nothing left to do afterwards.
	_, err = ca.newClient(keyPath)
	require.NoError(t, err)
	assert.Equal(t, 1, ca.keyChanges)
	assert.Equal(t, account, ca.accountOf(keyPath))
}

// TestNewClientRolloverLostResponse covers a key change that was applied by
// the CA although the request failed.
func TestNewClientRolloverLostResponse(t *testing.T) {
	ca := newFakeCA(t)
	keyPath := filepath.Join(t.TempDir(), "account.pem")
	writeP256Key(t, keyPath)
	ca.failKeyChange, ca.applyKeyChange = true, false
	_, err := ca.newClient(keyPath)
	require.NoError(t, err)
	account := ca.accountOf(keyPath)

	ca.applyKeyChange = true
	_, err = ca.newClient(keyPath)
	require.NoError(t, err)
	assert.Equal(t, 1, ca.keyChanges)
	assert.Equal(t, elliptic.P384(), curveOf(t, keyPath))
	assert.Equal(t, account, ca.accountOf(keyPath))
	assert.NoFileExists(t, pendingKeyPath(keyPath))
}

// TestNewClientCompletesInterruptedRollover covers a service that was stopped
// after the CA changed the key, but before the new key was put in place.
func TestNewClientCompletesInterruptedRollover(t *testing.T) {
	ca := newFakeCA(t)
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "account.pem")
	_, err := ca.newClient(keyPath)
	require.NoError(t, err)
	account := ca.accountOf(keyPath)

	// The CA knows the key stored as pending key, the key in place is stale.
	require.NoError(t, os.Rename(keyPath, pendingKeyPath(keyPath)))
	writeP256Key(t, keyPath)

	_, err = ca.newClient(keyPath)
	require.NoError(t, err)
	assert.Equal(t, account, ca.accountOf(keyPath))
	assert.Len(t, ca.accounts, 1, "no new account is registered for the stale key")
	assert.NoFileExists(t, pendingKeyPath(keyPath))
	assert.Zero(t, ca.keyChanges)
}

func TestNewClientIgnoresBrokenPendingKey(t *testing.T) {
	ca := newFakeCA(t)
	keyPath := filepath.Join(t.TempDir(), "account.pem")
	writeP256Key(t, keyPath)
	ca.failKeyChange, ca.applyKeyChange = true, false
	_, err := ca.newClient(keyPath)
	require.NoError(t, err)
	account := ca.accountOf(keyPath)
	require.NoError(t, os.WriteFile(pendingKeyPath(keyPath), []byte("-----BEGIN EC PRIV"), 0o600))

	ca.failKeyChange = false
	_, err = ca.newClient(keyPath)
	require.NoError(t, err)
	assert.Equal(t, elliptic.P384(), curveOf(t, keyPath))
	assert.Equal(t, account, ca.accountOf(keyPath))
	assert.NoFileExists(t, pendingKeyPath(keyPath))
}
