package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"

	"go.icco.me/etu-backend/internal/auth"
	"go.icco.me/etu-backend/internal/db"
	pb "go.icco.me/etu-backend/proto"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ApiKeysService implements the ApiKeysService gRPC service.
// The "Api" naming mirrors the proto-generated identifiers
// (pb.ApiKey, pb.ApiKeysServiceServer); renaming to the Go-idiomatic
// "APIKey" would break the gRPC server interface contract.
//
//nolint:revive // proto-generated naming
type ApiKeysService struct {
	pb.UnimplementedApiKeysServiceServer
	db       *db.DB
	verifier *auth.Authenticator
}

// NewApiKeysService creates a new ApiKeysService.
//
//nolint:revive // proto-generated naming
func NewApiKeysService(database *db.DB) *ApiKeysService {
	return &ApiKeysService{db: database}
}

// SetVerifier sets the authenticator VerifyApiKey shares with the auth interceptor.
func (s *ApiKeysService) SetVerifier(v *auth.Authenticator) {
	s.verifier = v
}

// CreateApiKey creates a new API key for a user.
//
//nolint:revive // proto-generated naming
func (s *ApiKeysService) CreateApiKey(ctx context.Context, req *pb.CreateApiKeyRequest) (*pb.CreateApiKeyResponse, error) {
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "name is required")
	}

	// Verify authorization
	if err := verifyUserAuthorization(ctx, req.UserId); err != nil {
		return nil, err
	}

	rawKey, keyHash, err := generateAPIKey()
	if err != nil {
		return nil, err
	}
	apiKey, err := s.db.CreateApiKey(ctx, req.UserId, req.Name, rawKey[:12], keyHash)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to create API key: %v", err)
	}
	return &pb.CreateApiKeyResponse{ApiKey: apiKeyToProto(apiKey), RawKey: rawKey}, nil
}

// generateAPIKey returns the one-time raw key and its storage hash.
func generateAPIKey() (string, string, error) {
	// Generate a random API key: etu_<64 hex characters>
	randomBytes := make([]byte, 32)
	if _, err := rand.Read(randomBytes); err != nil {
		return "", "", status.Errorf(codes.Internal, "failed to generate random bytes: %v", err)
	}
	rawKey := "etu_" + hex.EncodeToString(randomBytes)

	// Hash the full key for storage
	keyHash, err := bcrypt.GenerateFromPassword([]byte(rawKey), bcrypt.DefaultCost)
	if err != nil {
		return "", "", status.Errorf(codes.Internal, "failed to hash API key: %v", err)
	}

	return rawKey, string(keyHash), nil
}

// ListApiKeys lists all API keys for a user.
//
//nolint:revive // proto-generated naming
func (s *ApiKeysService) ListApiKeys(ctx context.Context, req *pb.ListApiKeysRequest) (*pb.ListApiKeysResponse, error) {
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}

	// Verify authorization
	if err := verifyUserAuthorization(ctx, req.UserId); err != nil {
		return nil, err
	}

	keys, err := s.db.ListApiKeys(ctx, req.UserId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list API keys: %v", err)
	}

	pbKeys := make([]*pb.ApiKey, len(keys))
	for i, k := range keys {
		pbKeys[i] = apiKeyToProto(&k)
	}

	return &pb.ListApiKeysResponse{
		ApiKeys: pbKeys,
	}, nil
}

// DeleteApiKey deletes an API key.
//
//nolint:revive // proto-generated naming
func (s *ApiKeysService) DeleteApiKey(ctx context.Context, req *pb.DeleteApiKeyRequest) (*pb.DeleteApiKeyResponse, error) {
	if req.UserId == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.KeyId == "" {
		return nil, status.Error(codes.InvalidArgument, "key_id is required")
	}

	// Verify authorization
	if err := verifyUserAuthorization(ctx, req.UserId); err != nil {
		return nil, err
	}

	deleted, err := s.db.DeleteApiKey(ctx, req.UserId, req.KeyId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to delete API key: %v", err)
	}

	return &pb.DeleteApiKeyResponse{
		Success: deleted,
	}, nil
}

// VerifyApiKey verifies an API key and returns the associated user ID.
//
//nolint:revive // proto-generated naming
func (s *ApiKeysService) VerifyApiKey(ctx context.Context, req *pb.VerifyApiKeyRequest) (*pb.VerifyApiKeyResponse, error) {
	if req.RawKey == "" {
		return nil, status.Error(codes.InvalidArgument, "raw_key is required")
	}
	if s.verifier == nil {
		return nil, status.Error(codes.Internal, "API key verifier not configured")
	}
	userID, err := s.verifier.VerifyAPIKey(ctx, req.RawKey)
	if errors.Is(err, auth.ErrInvalidAPIKey) {
		return &pb.VerifyApiKeyResponse{Valid: false}, nil
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to verify API key: %v", err)
	}
	return &pb.VerifyApiKeyResponse{Valid: true, UserId: &userID}, nil
}

// apiKeyToProto converts a db.ApiKey to a protobuf ApiKey
func apiKeyToProto(k *db.ApiKey) *pb.ApiKey {
	pbKey := &pb.ApiKey{
		Id:        k.ID,
		Name:      k.Name,
		KeyPrefix: k.KeyPrefix,
		CreatedAt: timestamppb.New(k.CreatedAt),
	}

	if k.LastUsed != nil {
		pbKey.LastUsed = timestamppb.New(*k.LastUsed)
	}

	return pbKey
}
