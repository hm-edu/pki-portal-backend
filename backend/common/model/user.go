package model

import (
	"context"
	"errors"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/hm-edu/portal-common/auth"
)

// User contains the basic user data provided using OIDC/OAuth2 Access Tokens
type User struct {
	FirstName             string `validate:"required"`
	LastName              string `validate:"required"`
	MiddleName            string
	Email                 string `validate:"required"`
	AdditionalSmimeEmails []string
	CommonName            string `validate:"required"`
	Student               bool
}

// UserFromContext builds the User from the claims of the authenticated user
// and performs a validation.
func UserFromContext(ctx context.Context, v *Validator) (*User, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return nil, errors.New("unable to extract user from request")
	}
	return UserFromClaims(claims, v)
}

// UserFromClaims builds the User from the claims of an access token and
// performs a validation.
func UserFromClaims(claims jwt.MapClaims, v *Validator) (*User, error) {
	r := &User{}
	r.FirstName, _ = claims["given_name"].(string)
	r.LastName, _ = claims["family_name"].(string)
	r.CommonName, _ = claims["name"].(string)
	r.Email, _ = claims["email"].(string)
	if claim, ok := claims["additional_smime_emails"].([]any); ok {
		for _, v := range claim {
			if email, ok := v.(string); ok {
				r.AdditionalSmimeEmails = append(r.AdditionalSmimeEmails, email)
			}
		}
	}
	switch claim := claims["eduPersonScopedAffiliation"].(type) {
	case string:
		r.Student = strings.Contains(claim, "student@")
	case []string:
		for _, affiliation := range claim {
			r.Student = r.Student || strings.Contains(affiliation, "student@")
		}
	}
	if err := v.Validate(r); err != nil {
		return nil, err
	}
	return r, nil
}
