// Package auth authenticates the users of the public API using the OAuth2
// access tokens (JWT) issued by the identity provider.
package auth

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/hm-edu/portal-common/helper"
	"github.com/hm-edu/portal-common/logging"
	"go.uber.org/zap"
)

// TokenParser parses and validates a raw access token.
type TokenParser func(token string) (*jwt.Token, error)

// NewTokenParser returns a TokenParser accepting the tokens that are signed
// with one of the keys published at jwksURI and are issued for the given
// audience.
func NewTokenParser(jwksURI string, audience string) (TokenParser, error) {
	jwks, err := keyfunc.NewDefault([]string{jwksURI})
	if err != nil {
		return nil, err
	}
	return func(token string) (*jwt.Token, error) {
		return GetToken(token, jwks, audience)
	}, nil
}

// GetToken parses the JWT and also performs a check on the passed audience.
func GetToken(auth string, keyfunc keyfunc.Keyfunc, aud string) (*jwt.Token, error) {
	// claims are of type `jwt.MapClaims` when token is created with `jwt.Parse`
	token, err := jwt.Parse(auth, keyfunc.Keyfunc, jwt.WithExpirationRequired(), jwt.WithAudience(aud))
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, errors.New("invalid token")
	}
	return token, nil
}

type claimsKey struct{}

// NewContext returns a context carrying the claims of an authenticated user.
func NewContext(ctx context.Context, claims jwt.MapClaims) context.Context {
	return context.WithValue(ctx, claimsKey{}, claims)
}

// ClaimsFromContext returns the claims of the authenticated user.
func ClaimsFromContext(ctx context.Context) (jwt.MapClaims, bool) {
	claims, ok := ctx.Value(claimsKey{}).(jwt.MapClaims)
	return claims, ok
}

// UserFromContext returns the user (the e-mail address) the call was
// authenticated for.
func UserFromContext(ctx context.Context) (string, error) {
	claims, ok := ClaimsFromContext(ctx)
	if !ok {
		return "", errors.New("unable to extract user from request")
	}
	email, ok := claims["email"].(string)
	if !ok || email == "" {
		return "", errors.New("email not found in token")
	}
	return email, nil
}

// ServerInterceptor returns an interceptor that only accepts calls carrying a
// valid access token as bearer token in the Authorization header. The claims
// of the token are available to the handlers using ClaimsFromContext.
//
// scopes maps the fully qualified name of a service to the scope a token
// needs for calling it. Services that are not listed are available to every
// authenticated user.
func ServerInterceptor(parse TokenParser, scopes map[string]string) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			info, ok := connect.CallInfoForServerContext(ctx)
			if !ok {
				return connect.NewError(connect.CodeUnauthenticated, "missing or malformed jwt")
			}
			raw, ok := bearerToken(info.RequestHeader().Get("Authorization"))
			if !ok {
				return connect.NewError(connect.CodeUnauthenticated, "missing or malformed jwt")
			}
			token, err := parse(raw)
			if err != nil {
				return connect.NewError(connect.CodeUnauthenticated, "invalid or expired jwt").WithCause(err)
			}
			claims, ok := token.Claims.(jwt.MapClaims)
			if !ok {
				return connect.NewError(connect.CodeUnauthenticated, "invalid or expired jwt")
			}

			if scope := scopes[serviceOf(spec.Procedure)]; scope != "" {
				granted, _ := ExtractScopes(claims)
				if !helper.Contains(granted, scope) {
					return connect.Errorf(connect.CodePermissionDenied, "scope %s missing", scope)
				}
			}

			ctx = NewContext(ctx, claims)
			if sub, ok := claims["sub"].(string); ok {
				ctx = logging.NewContext(ctx, logging.FromContext(ctx).With(zap.String("user", sub)))
			}
			return next(ctx, spec, stream)
		}
	}
}

// bearerToken extracts the token from the value of an Authorization header.
func bearerToken(header string) (string, bool) {
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	return header[len(prefix):], true
}

// serviceOf returns the fully qualified service name of a procedure
// ("/<service>/<method>").
func serviceOf(procedure string) string {
	service, _, _ := strings.Cut(strings.TrimPrefix(procedure, "/"), "/")
	return service
}
