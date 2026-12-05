package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/application/repository"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// newMCPUserTokenTestService runs the real repository on in-memory SQLite
// with a movable clock.
func newMCPUserTokenTestService(t *testing.T) (*mcpUserTokenService, *gorm.DB, *time.Time) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&types.MCPUserToken{}, &types.Tenant{}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	svc := NewMCPUserTokenService(repository.NewMCPUserTokenRepository(db)).(*mcpUserTokenService)
	svc.now = func() time.Time { return now }
	return svc, db, &now
}

func TestMCPUserTokenCreateAuthenticateList(t *testing.T) {
	svc, db, _ := newMCPUserTokenTestService(t)
	ctx := context.Background()

	tok, plain, err := svc.Create(ctx, "u1", 7, "  Claude Code  ", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, types.MCPUserTokenPrefix) || len(plain) < len(types.MCPUserTokenPrefix)+40 {
		t.Fatalf("token %q lacks the prefix or entropy", plain)
	}
	if tok.Name != "Claude Code" || tok.TenantID != 7 || tok.UserID != "u1" || tok.ExpiresAt != nil {
		t.Fatalf("row = %+v", tok)
	}
	if tok.TokenHash == plain || tok.TokenHash != HashMCPEndpointToken(plain) || strings.Contains(tok.TokenHint, plain) {
		t.Fatal("only the hash and a short hint may be stored")
	}
	var stored types.MCPUserToken
	if err := db.First(&stored, "id = ?", tok.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.TokenHash != HashMCPEndpointToken(plain) {
		t.Fatal("stored hash mismatch")
	}

	got, err := svc.Authenticate(ctx, plain)
	if err != nil || got.ID != tok.ID {
		t.Fatalf("authenticate = %v %v", got, err)
	}
	for _, bad := range []string{"", "mcpu_", "mcp_" + plain[5:], plain + "x", "sk-abc"} {
		if _, err := svc.Authenticate(ctx, bad); !errors.Is(err, ErrMCPUserTokenInvalid) {
			t.Errorf("Authenticate(%q) = %v, want invalid", bad, err)
		}
	}

	rows, err := svc.List(ctx, "u1")
	if err != nil || len(rows) != 1 {
		t.Fatalf("list = %v %v", rows, err)
	}
	// The hash never leaves the server: json:"-".
	raw, _ := json.Marshal(rows[0])
	if strings.Contains(string(raw), tok.TokenHash) || strings.Contains(string(raw), "token_hash") {
		t.Fatalf("serialized token leaks the hash: %s", raw)
	}
	if other, _ := svc.List(ctx, "u2"); len(other) != 0 {
		t.Fatalf("another user's list = %v", other)
	}
}

func TestMCPUserTokenCreateValidation(t *testing.T) {
	svc, _, _ := newMCPUserTokenTestService(t)
	cases := []struct {
		name   string
		user   string
		tok    string
		days   int
		status int
	}{
		{"empty name", "u1", "  ", 0, http.StatusBadRequest},
		{"long name", "u1", strings.Repeat("a", 256), 0, http.StatusBadRequest},
		{"negative expiry", "u1", "n", -1, http.StatusBadRequest},
		{"expiry too far", "u1", "n", 3651, http.StatusBadRequest},
		{"synthetic user", "system-7", "n", 0, http.StatusForbidden},
		{"no user", "", "n", 0, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := svc.Create(context.Background(), tc.user, 1, tc.tok, tc.days)
			appErr, ok := apperrors.IsAppError(err)
			if !ok || appErr.HTTPCode != tc.status {
				t.Fatalf("err = %v, want HTTP %d", err, tc.status)
			}
		})
	}
}

func TestMCPUserTokenLimitCountsLiveTokensOnly(t *testing.T) {
	svc, _, now := newMCPUserTokenTestService(t)
	ctx := context.Background()
	var ids []string
	for i := 0; i < types.MaxLiveMCPUserTokens; i++ {
		days := 0
		if i == 0 {
			days = 1 // expires tomorrow
		}
		tok, _, err := svc.Create(ctx, "u1", 0, fmt.Sprintf("t%d", i), days)
		if err != nil {
			t.Fatalf("token %d: %v", i, err)
		}
		ids = append(ids, tok.ID)
	}
	_, _, err := svc.Create(ctx, "u1", 0, "sixth", 0)
	appErr, ok := apperrors.IsAppError(err)
	if !ok || appErr.HTTPCode != http.StatusConflict {
		t.Fatalf("6th token err = %v, want 409", err)
	}
	// someone else is not limited by u1's tokens
	if _, _, err := svc.Create(ctx, "u2", 0, "other", 0); err != nil {
		t.Fatal(err)
	}
	// a revoked token frees a slot
	if err := svc.Revoke(ctx, "u1", ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Create(ctx, "u1", 0, "after revoke", 0); err != nil {
		t.Fatalf("slot of a revoked token: %v", err)
	}
	// an expired token frees a slot too
	*now = now.Add(48 * time.Hour)
	if _, _, err := svc.Create(ctx, "u1", 0, "after expiry", 0); err != nil {
		t.Fatalf("slot of an expired token: %v", err)
	}
}

func TestMCPUserTokenRevokeAndExpiry(t *testing.T) {
	svc, _, now := newMCPUserTokenTestService(t)
	ctx := context.Background()
	tok, plain, err := svc.Create(ctx, "u1", 7, "a", 30)
	if err != nil {
		t.Fatal(err)
	}
	if tok.ExpiresAt == nil || !tok.ExpiresAt.Equal(now.AddDate(0, 0, 30)) {
		t.Fatalf("expires_at = %v", tok.ExpiresAt)
	}
	// another person's id is not found, and stays usable
	if err := svc.Revoke(ctx, "u2", tok.ID); !errors.Is(err, ErrMCPUserTokenNotFound) {
		t.Fatalf("foreign revoke = %v", err)
	}
	if _, err := svc.Authenticate(ctx, plain); err != nil {
		t.Fatal(err)
	}
	// expiry
	saved := *now
	*now = now.AddDate(0, 0, 31)
	if _, err := svc.Authenticate(ctx, plain); !errors.Is(err, ErrMCPUserTokenExpired) {
		t.Fatalf("expired token = %v", err)
	}
	*now = saved
	// own revoke, then twice is not found
	if err := svc.Revoke(ctx, "u1", tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, plain); !errors.Is(err, ErrMCPUserTokenInvalid) {
		t.Fatalf("revoked token = %v", err)
	}
	if err := svc.Revoke(ctx, "u1", tok.ID); !errors.Is(err, ErrMCPUserTokenNotFound) {
		t.Fatalf("second revoke = %v", err)
	}
	if rows, _ := svc.List(ctx, "u1"); len(rows) != 0 {
		t.Fatalf("revoked tokens must not be listed: %v", rows)
	}
}

func TestMCPUserTokenRevokeAllForUser(t *testing.T) {
	svc, _, _ := newMCPUserTokenTestService(t)
	ctx := context.Background()
	_, a, _ := svc.Create(ctx, "u1", 1, "a", 0)
	_, b, _ := svc.Create(ctx, "u1", 0, "b", 0)
	_, other, _ := svc.Create(ctx, "u2", 1, "c", 0)
	n, err := svc.RevokeAllForUser(ctx, "u1")
	if err != nil || n != 2 {
		t.Fatalf("revoked %d, %v", n, err)
	}
	for _, p := range []string{a, b} {
		if _, err := svc.Authenticate(ctx, p); !errors.Is(err, ErrMCPUserTokenInvalid) {
			t.Fatalf("token survived revoke-all: %v", err)
		}
	}
	if _, err := svc.Authenticate(ctx, other); err != nil {
		t.Fatalf("another user's token must survive: %v", err)
	}
}

func TestMCPUserTokenOrgMemberKBAccessSwitch(t *testing.T) {
	svc, db, _ := newMCPUserTokenTestService(t)
	ctx := context.Background()
	if err := db.Create(&types.Tenant{ID: 7, Name: "Org", Kind: types.TenantKindWorkspace}).Error; err != nil {
		t.Fatal(err)
	}
	if on, err := svc.GetOrgMemberKBAccess(ctx, 7); err != nil || on {
		t.Fatalf("default = %v %v, want off", on, err)
	}
	if err := svc.SetOrgMemberKBAccess(ctx, 7, true); err != nil {
		t.Fatal(err)
	}
	if on, _ := svc.GetOrgMemberKBAccess(ctx, 7); !on {
		t.Fatal("switch on not stored")
	}
	// switching off must persist (UpdateTenant's Updates() would skip false)
	if err := svc.SetOrgMemberKBAccess(ctx, 7, false); err != nil {
		t.Fatal(err)
	}
	if on, _ := svc.GetOrgMemberKBAccess(ctx, 7); on {
		t.Fatal("switch off not stored")
	}
	if err := svc.SetOrgMemberKBAccess(ctx, 99, true); err == nil {
		t.Fatal("unknown organization must fail")
	}
	if err := svc.SetOrgMemberKBAccess(ctx, 0, true); err == nil {
		t.Fatal("tenant 0 must fail")
	}
}

type recordingMCPRevoker struct{ users []string }

func (r *recordingMCPRevoker) RevokeAllForUser(_ context.Context, userID string) (int64, error) {
	r.users = append(r.users, userID)
	return 1, nil
}

// A password change or an admin reset revokes the personal MCP tokens; a
// web logout leaves the person's agents connected.
func TestPasswordChangeRevokesMCPTokensButLogoutDoesNot(t *testing.T) {
	ctx := context.Background()
	tokenRepo := &stubAuthTokenRepo{tokens: map[string]*types.AuthToken{}}
	svc := newAuthTestUserService(tokenRepo)
	revoker := &recordingMCPRevoker{}
	svc.SetMCPUserTokenRevoker(revoker)
	repo := svc.userRepo.(*stubUserRepoForAuth)
	hashed, err := bcrypt.GenerateFromPassword([]byte("OldSecure9"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	repo.users["user-1"].PasswordHash = string(hashed)

	logoutToken := signTestJWT(jwt.MapClaims{"user_id": "user-1", "type": "access", "exp": time.Now().Add(-time.Hour).Unix()})
	if err := svc.Logout(ctx, logoutToken); err != nil {
		t.Fatal(err)
	}
	if len(revoker.users) != 0 {
		t.Fatalf("logout revoked MCP tokens: %v", revoker.users)
	}
	if err := svc.ChangePassword(ctx, "user-1", "wrong-pass", "NewSecure9"); err == nil {
		t.Fatal("wrong old password must fail")
	}
	if len(revoker.users) != 0 {
		t.Fatalf("a failed change revoked MCP tokens: %v", revoker.users)
	}
	if err := svc.ChangePassword(ctx, "user-1", "OldSecure9", "NewSecure9"); err != nil {
		t.Fatal(err)
	}
	if err := svc.AdminResetPassword(ctx, "user-1", "OtherSecure9"); err != nil {
		t.Fatal(err)
	}
	if len(revoker.users) != 2 || revoker.users[0] != "user-1" || revoker.users[1] != "user-1" {
		t.Fatalf("MCP token revocations = %v, want change + reset", revoker.users)
	}
}
