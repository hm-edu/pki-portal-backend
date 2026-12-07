package rpc

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/golang-jwt/jwt/v5"
	"github.com/hm-edu/portal-common/api"
	"github.com/hm-edu/portal-common/auth"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/gen/portal/v1/portalv1connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type eabService struct {
	portalv1connect.UnimplementedEabServiceHandler
}

func (eabService) ListKeys(ctx context.Context, _ *portalv1.ListKeysRequest) (*portalv1.ListKeysResponse, error) {
	user, err := auth.UserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	return &portalv1.ListKeysResponse{Keys: []*portalv1.ExternalAccountKey{{Id: "key-of-" + user, KeyBytes: "c2VjcmV0"}}}, nil
}

func (eabService) CreateKey(_ context.Context, req *portalv1.CreateKeyRequest) (*portalv1.CreateKeyResponse, error) {
	return &portalv1.CreateKeyResponse{Key: &portalv1.ExternalAccountKey{Id: "new", Comment: req.GetComment()}}, nil
}

// fakeParser accepts the tokens "<email>" and "<email>:<scope>".
func fakeParser(token string) (*jwt.Token, error) {
	if token == "invalid" {
		return nil, errors.New("signature is invalid")
	}
	email, scope, _ := strings.Cut(token, ":")
	return &jwt.Token{Valid: true, Claims: jwt.MapClaims{"sub": email, "email": email, "scope": "openid " + scope}}, nil
}

// servePublic starts a public server providing the EabService and returns its
// base URL.
func servePublic(t *testing.T, healthy func(context.Context) error) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	config := &api.Config{CorsAllowedOrigins: []string{"https://portal.example.edu"}}
	scopes := map[string]string{portalv1connect.EabServiceName: "EAB"}
	srv := newPublicServer(config, zap.NewNop(), fakeParser, scopes, healthy, func(server *connect.Server) {
		portalv1connect.RegisterEabServiceHandler(server, eabService{})
	})
	stopCh := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Serve(listener, stopCh)
	}()
	t.Cleanup(func() {
		close(stopCh)
		<-done
	})
	return "http://" + listener.Addr().String()
}

// withToken returns a context sending the given bearer token.
func withToken(ctx context.Context, token string) context.Context {
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+token)
	return ctx
}

func TestPublicServerAuthentication(t *testing.T) {
	baseURL := servePublic(t, nil)
	rpcClient := connect.NewClient(connecthttp.NewTransport(http.DefaultClient, baseURL))
	eab := portalv1connect.NewEabServiceClient(rpcClient)
	user := portalv1connect.NewUserServiceClient(rpcClient)

	// No token at all.
	_, err := eab.ListKeys(t.Context(), &portalv1.ListKeysRequest{})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = user.WhoAmI(t.Context(), &portalv1.WhoAmIRequest{})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	// Token rejected by the parser.
	_, err = eab.ListKeys(withToken(t.Context(), "invalid"), &portalv1.ListKeysRequest{})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.NotContains(t, err.Error(), "signature", "details of the token validation must not be leaked")

	// Valid token without the scope required by the service.
	_, err = eab.ListKeys(withToken(t.Context(), "max@example.edu:Domains"), &portalv1.ListKeysRequest{})
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	// ... which is still sufficient for the services requiring no scope.
	who, err := user.WhoAmI(withToken(t.Context(), "max@example.edu:Domains"), &portalv1.WhoAmIRequest{})
	require.NoError(t, err)
	assert.Equal(t, "max@example.edu", who.GetEmail())

	// Valid token with the required scope.
	keys, err := eab.ListKeys(withToken(t.Context(), "max@example.edu:EAB"), &portalv1.ListKeysRequest{})
	require.NoError(t, err)
	assert.Equal(t, "key-of-max@example.edu", keys.GetKeys()[0].GetId())
}

// TestPublicServerValidation ensures requests violating the rules of the
// proto definitions never reach the handlers.
func TestPublicServerValidation(t *testing.T) {
	baseURL := servePublic(t, nil)
	eab := portalv1connect.NewEabServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, baseURL)))
	ctx := withToken(t.Context(), "max@example.edu:EAB")

	resp, err := eab.CreateKey(ctx, &portalv1.CreateKeyRequest{Comment: "Webserver: www.example.edu (März)"})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "parentheses are not allowed")
	assert.Nil(t, resp)

	resp, err = eab.CreateKey(ctx, &portalv1.CreateKeyRequest{Comment: "Webserver: www.example.edu - März"})
	require.NoError(t, err)
	assert.Equal(t, "Webserver: www.example.edu - März", resp.GetKey().GetComment())

	_, err = eab.CreateKey(ctx, &portalv1.CreateKeyRequest{Comment: "<script>"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "comment: ")
	var connectErr *connect.Error
	require.ErrorAs(t, err, &connectErr)
	require.Len(t, connectErr.Details(), 1)
	detail, err := connectproto.UnmarshalErrorDetail(connectErr.Details()[0])
	require.NoError(t, err)
	violations, ok := detail.(*validate.Violations)
	require.True(t, ok)
	require.Len(t, violations.GetViolations(), 1)
	assert.Equal(t, "string.pattern", violations.GetViolations()[0].GetRuleId())

	// The reason is only revealed to authenticated callers.
	_, err = eab.CreateKey(t.Context(), &portalv1.CreateKeyRequest{Comment: "<script>"})
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// TestPublicServerJSON calls the API like a browser or curl does: a plain
// HTTP POST with a JSON body.
func TestPublicServerJSON(t *testing.T) {
	baseURL := servePublic(t, nil)

	post := func(token string) (status int, contentType string, body string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+"/portal.v1.EabService/ListKeys", strings.NewReader("{}"))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, resp.Header.Get("Content-Type"), string(data)
	}

	status, contentType, body := post("max@example.edu:EAB")
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "application/json", contentType)
	assert.JSONEq(t, `{"keys":[{"id":"key-of-max@example.edu","keyBytes":"c2VjcmV0"}]}`, body)

	status, _, body = post("")
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.JSONEq(t, `{"code":"unauthenticated","message":"missing or malformed jwt"}`, body)

	status, _, _ = post("max@example.edu")
	assert.Equal(t, http.StatusForbidden, status)
}

func TestPublicServerCORS(t *testing.T) {
	baseURL := servePublic(t, nil)

	preflight := func(origin string) http.Header {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions, baseURL+"/portal.v1.EabService/ListKeys", nil)
		require.NoError(t, err)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", http.MethodPost)
		// Browsers send the names lower-cased and sorted.
		req.Header.Set("Access-Control-Request-Headers", "authorization,baggage,connect-protocol-version,content-type,sentry-trace")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.Header
	}

	header := preflight("https://portal.example.edu")
	assert.Equal(t, "https://portal.example.edu", header.Get("Access-Control-Allow-Origin"))
	assert.Contains(t, header.Get("Access-Control-Allow-Methods"), http.MethodPost)
	assert.NotEmpty(t, header.Get("Access-Control-Allow-Headers"))

	header = preflight("https://evil.example.com")
	assert.Empty(t, header.Get("Access-Control-Allow-Origin"))
}

func TestPublicServerProbes(t *testing.T) {
	var healthErr error
	baseURL := servePublic(t, func(context.Context) error { return healthErr })

	get := func(path string) (int, string) {
		resp, err := http.Get(baseURL + path)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}

	// The probes are reachable without a token.
	status, body := get("/readyz")
	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"status":"OK"}`, body)

	status, body = get("/healthz")
	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"status":"OK"}`, body)

	healthErr = errors.New("database is down")
	status, body = get("/healthz")
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.JSONEq(t, `{"status":"Service Unavailable"}`, body)
}
