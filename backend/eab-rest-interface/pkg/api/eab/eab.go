package eab

import (
	"context"
	b64 "encoding/base64"
	"regexp"

	"connectrpc.com/connect/v2"
	"github.com/getsentry/sentry-go"
	"github.com/hm-edu/eab-rest-interface/ent"
	"github.com/hm-edu/eab-rest-interface/ent/eabkey"
	"github.com/hm-edu/eab-rest-interface/pkg/database"
	"github.com/hm-edu/portal-common/auth"
	portalv1 "github.com/hm-edu/portal-common/gen/portal/v1"
	"github.com/hm-edu/portal-common/helper"
	"github.com/hm-edu/portal-common/logging"
	"github.com/smallstep/certificates/acme"
	"google.golang.org/protobuf/types/known/timestamppb"

	"go.uber.org/zap"
)

// commentPattern describes the comments that are accepted for a key.
var commentPattern = regexp.MustCompile(`^[a-zA-Z0-9-_.: üäöÄÖÜß]*$`)

// ListKeys gets all existing external account keys of the user.
func (h *Handler) ListKeys(ctx context.Context, _ *portalv1.ListKeysRequest) (*portalv1.ListKeysResponse, error) {
	logger := logging.FromContext(ctx)

	user, err := userFromContext(ctx)
	if err != nil {
		logger.Error("Error getting user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Error getting user from request").WithCause(err)
	}

	logger.Info("Requesting external account keys")
	keys, _, err := database.DB.NoSQL.GetExternalAccountKeys(ctx, h.provisionerID, "", -1)
	if err != nil {
		logger.Error("Failed to get external account keys", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Failed to get external account keys").WithCause(err)
	}
	mappedKeys, err := database.DB.Db.EABKey.Query().Where(eabkey.User(user)).All(ctx)
	if err != nil {
		logger.Error("Failed to get external account keys", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Failed to get external account keys").WithCause(err)
	}
	keys = helper.Where(keys, func(key *acme.ExternalAccountKey) bool {
		return helper.Any(mappedKeys, func(x *ent.EABKey) bool { return key.ID == x.EabKey })
	})
	response := helper.Map(keys, keyToOutput)
	for _, key := range response {
		for _, mappedKey := range mappedKeys {
			if key.Id == mappedKey.EabKey {
				key.Comment = mappedKey.Comment
				break
			}
		}
	}
	return &portalv1.ListKeysResponse{Keys: response}, nil
}

// CreateKey creates a new external account key.
func (h *Handler) CreateKey(ctx context.Context, req *portalv1.CreateKeyRequest) (*portalv1.CreateKeyResponse, error) {
	logger := logging.FromContext(ctx)

	user, err := userFromContext(ctx)
	if err != nil {
		logger.Error("Error getting user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	if !commentPattern.MatchString(req.GetComment()) {
		logger.Error("Validating request failed", zap.String("comment", req.GetComment()))
		return nil, connect.Errorf(connect.CodeInvalidArgument, "comment must match regex %s", commentPattern)
	}

	logger.Info("Requesting new external account key")
	key, err := database.DB.NoSQL.CreateExternalAccountKey(ctx, h.provisionerID, "")
	if err != nil {
		logger.Error("Failed to create new external account key", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Failed to create external account key").WithCause(err)
	}
	_, err = database.DB.Db.EABKey.Create().SetEabKey(key.ID).SetUser(user).SetComment(req.GetComment()).Save(ctx)
	if err != nil {
		logger.Error("Failed to create new external account key", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Failed to create external account key").WithCause(err)
	}
	logger.Info("Created new external account key", zap.String("keyid", key.ID))
	response := keyToOutput(key)
	response.Comment = req.GetComment()
	return &portalv1.CreateKeyResponse{Key: response}, nil
}

// DeleteKey deletes an existing external account key.
func (h *Handler) DeleteKey(ctx context.Context, req *portalv1.DeleteKeyRequest) (*portalv1.DeleteKeyResponse, error) {
	logger := logging.FromContext(ctx)

	user, err := userFromContext(ctx)
	if err != nil {
		logger.Error("Failed to get user from request", zap.Error(err))
		return nil, connect.NewError(connect.CodeInvalidArgument, "Invalid Request").WithCause(err)
	}

	key := req.GetId()
	logger = logger.With(zap.String("keyid", key))
	logger.Info("Requesting deletion of external account key")
	mapping, err := database.DB.Db.EABKey.Query().Where(eabkey.And(eabkey.User(user), eabkey.EabKey(key))).First(ctx)
	if err != nil {
		logger.Error("Failed to get external account keys", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Failed to get external account keys").WithCause(err)
	}
	err = database.DB.NoSQL.DeleteExternalAccountKey(ctx, h.provisionerID, key)
	if err != nil {
		logger.Error("Failed to delete external account key", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Failed to delete external account key").WithCause(err)
	}
	err = database.DB.Db.EABKey.DeleteOne(mapping).Exec(ctx)
	if err != nil {
		logger.Error("Failed to delete external account key", zap.Error(err))
		return nil, connect.NewError(connect.CodeInternal, "Failed to delete external account key").WithCause(err)
	}
	return &portalv1.DeleteKeyResponse{}, nil
}

// keyToOutput converts an external account key to the representation of the
// public API.
func keyToOutput(key *acme.ExternalAccountKey) *portalv1.ExternalAccountKey {
	out := &portalv1.ExternalAccountKey{
		Id:       key.ID,
		KeyBytes: b64.RawURLEncoding.EncodeToString(key.HmacKey),
	}
	if !key.BoundAt.IsZero() {
		out.BoundAt = timestamppb.New(key.BoundAt)
	}
	return out
}

// userFromContext extracts the user from the token of the call and attaches
// it to the Sentry scope of the call.
func userFromContext(ctx context.Context) (string, error) {
	user, err := auth.UserFromContext(ctx)
	if err != nil {
		return "", err
	}
	if hub := sentry.GetHubFromContext(ctx); hub != nil {
		hub.ConfigureScope(func(scope *sentry.Scope) {
			scope.SetUser(sentry.User{Email: user})
		})
	}
	return user, nil
}
