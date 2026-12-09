package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Tencent/WeKnora/internal/types"
)

// Locking an account revokes its sessions and the access token it still
// holds fails on the very next request.
func TestSetUserActiveLockRevokesTokensAndRejectsInFlightAccess(t *testing.T) {
	ctx := context.Background()
	tokenRepo := &stubAuthTokenRepo{tokens: map[string]*types.AuthToken{}}
	svc := newDisabledUserService(tokenRepo) // user-2 is active

	access := signTestJWT(jwt.MapClaims{"user_id": "user-2", "exp": time.Now().Add(time.Hour).Unix()})
	tokenRepo.tokens[access] = &types.AuthToken{UserID: "user-2", Token: access, TokenType: "access_token"}
	if _, _, err := svc.ValidateToken(ctx, access); err != nil {
		t.Fatalf("ValidateToken before lock: %v", err)
	}

	user, changed, err := svc.SetUserActive(ctx, "user-2", "admin", false)
	if err != nil || !changed || user.IsActive {
		t.Fatalf("SetUserActive = %+v, %v, %v; want locked + changed", user, changed, err)
	}
	if len(tokenRepo.revokedUserIDs) != 1 || tokenRepo.revokedUserIDs[0] != "user-2" {
		t.Fatalf("revoked users = %v, want [user-2]", tokenRepo.revokedUserIDs)
	}
	// The stub does not flip IsRevoked, so this proves the active check
	// itself rejects the token still in the client's hands.
	if _, _, err := svc.ValidateToken(ctx, access); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("ValidateToken after lock = %v, want ErrUserDisabled", err)
	}
}

func TestSetUserActiveUnlockKeepsTokens(t *testing.T) {
	tokenRepo := &stubAuthTokenRepo{tokens: map[string]*types.AuthToken{}}
	svc := newDisabledUserService(tokenRepo) // user-1 is locked

	user, changed, err := svc.SetUserActive(context.Background(), "user-1", "admin", true)
	if err != nil || !changed || !user.IsActive {
		t.Fatalf("SetUserActive(unlock) = %+v, %v, %v", user, changed, err)
	}
	if len(tokenRepo.revokedUserIDs) != 0 {
		t.Fatalf("unlock revoked tokens: %v", tokenRepo.revokedUserIDs)
	}
}
