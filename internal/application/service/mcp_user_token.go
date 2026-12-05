package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

var (
	// ErrMCPUserTokenNotFound: no unrevoked token of the caller has this id
	// (another person's id included, indistinguishably).
	ErrMCPUserTokenNotFound = errors.New("mcp token not found")
	// ErrMCPUserTokenInvalid: the presented token is unknown or revoked.
	ErrMCPUserTokenInvalid = errors.New("mcp token invalid")
	// ErrMCPUserTokenExpired: the presented token passed its expiry.
	ErrMCPUserTokenExpired = errors.New("mcp token expired")
)

const (
	mcpUserTokenMaxExpiryDays = 3650
	mcpUserTokenMaxNameLen    = 255
)

type mcpUserTokenService struct {
	repo interfaces.MCPUserTokenRepository
	now  func() time.Time
}

// NewMCPUserTokenService creates the personal MCP token service.
func NewMCPUserTokenService(repo interfaces.MCPUserTokenRepository) interfaces.MCPUserTokenService {
	return &mcpUserTokenService{repo: repo, now: time.Now}
}

// generateMCPUserToken uses the endpoint token's entropy (32 random bytes).
func generateMCPUserToken() (string, error) {
	buf := make([]byte, mcpEndpointTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return types.MCPUserTokenPrefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

func (s *mcpUserTokenService) Create(
	ctx context.Context, userID string, tenantID uint64, name string, expiresInDays int,
) (*types.MCPUserToken, string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || types.IsSyntheticUserID(userID) {
		return nil, "", apperrors.NewForbiddenError("personal MCP tokens belong to a signed-in person")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", apperrors.NewBadRequestError("name is required")
	}
	if len(name) > mcpUserTokenMaxNameLen {
		return nil, "", apperrors.NewBadRequestError("name is too long")
	}
	if expiresInDays < 0 || expiresInDays > mcpUserTokenMaxExpiryDays {
		return nil, "", apperrors.NewBadRequestError(
			fmt.Sprintf("expires_in_days must be between 0 (no expiry) and %d", mcpUserTokenMaxExpiryDays))
	}
	token, err := generateMCPUserToken()
	if err != nil {
		return nil, "", err
	}
	now := s.now()
	row := &types.MCPUserToken{
		UserID:    userID,
		TenantID:  tenantID,
		Name:      name,
		TokenHash: HashMCPEndpointToken(token),
		TokenHint: mcpEndpointTokenHint(token),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if expiresInDays > 0 {
		exp := now.AddDate(0, 0, expiresInDays)
		row.ExpiresAt = &exp
	}
	ok, err := s.repo.CreateWithinLimit(ctx, row, types.MaxLiveMCPUserTokens, now)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", apperrors.NewConflictError(fmt.Sprintf(
			"you already have %d active MCP tokens; revoke one before creating another", types.MaxLiveMCPUserTokens))
	}
	return row, token, nil
}

func (s *mcpUserTokenService) List(ctx context.Context, userID string) ([]*types.MCPUserToken, error) {
	return s.repo.ListByUser(ctx, strings.TrimSpace(userID))
}

func (s *mcpUserTokenService) Revoke(ctx context.Context, userID, id string) error {
	ok, err := s.repo.Revoke(ctx, strings.TrimSpace(userID), strings.TrimSpace(id), s.now())
	if err != nil {
		return err
	}
	if !ok {
		return ErrMCPUserTokenNotFound
	}
	return nil
}

func (s *mcpUserTokenService) RevokeAllForUser(ctx context.Context, userID string) (int64, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 0, nil
	}
	return s.repo.RevokeAllByUser(ctx, userID, s.now())
}

func (s *mcpUserTokenService) Authenticate(ctx context.Context, token string) (*types.MCPUserToken, error) {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, types.MCPUserTokenPrefix) || len(token) <= len(types.MCPUserTokenPrefix) {
		return nil, ErrMCPUserTokenInvalid
	}
	// The lookup is by hash, so the plaintext is never compared directly.
	tok, err := s.repo.GetByTokenHash(ctx, HashMCPEndpointToken(token))
	if err != nil {
		return nil, err
	}
	if tok == nil || tok.RevokedAt != nil {
		return nil, ErrMCPUserTokenInvalid
	}
	if tok.Expired(s.now()) {
		return nil, ErrMCPUserTokenExpired
	}
	return tok, nil
}

func (s *mcpUserTokenService) TouchLastUsed(ctx context.Context, id string) error {
	return s.repo.TouchLastUsed(ctx, id)
}

func (s *mcpUserTokenService) GetOrgMemberKBAccess(ctx context.Context, tenantID uint64) (bool, error) {
	if tenantID == 0 {
		return false, apperrors.NewBadRequestError("organization required")
	}
	return s.repo.GetTenantMemberKBAccess(ctx, tenantID)
}

func (s *mcpUserTokenService) SetOrgMemberKBAccess(ctx context.Context, tenantID uint64, enabled bool) error {
	if tenantID == 0 {
		return apperrors.NewBadRequestError("organization required")
	}
	return s.repo.SetTenantMemberKBAccess(ctx, tenantID, enabled)
}
