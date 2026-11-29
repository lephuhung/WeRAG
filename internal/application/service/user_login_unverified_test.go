package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// Login refuses a right password while the address is unconfirmed and says
// so, so the client can offer the resend. (The switch-off path goes on to
// token generation, which needs the full wiring; it is covered by
// VerificationRequired + the handler tests.)
func TestLoginRefusesUnconfirmedEmail(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:login_unverified?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.TenantMember{}, &types.AuthToken{}))
	hash, _ := bcrypt.GenerateFromPassword([]byte("Passw0rd!"), bcrypt.MinCost)
	require.NoError(t, db.Omit("tenant_id").Create(&types.User{ID: "u1", Username: "u1", Email: "an@example.com", PasswordHash: string(hash), IsActive: true}).Error)

	settings := &mailSettings{values: map[string]any{}}
	svc := &userService{userRepo: repository.NewUserRepository(db), systemSettingSvc: settings}
	ctx := context.Background()

	// wrong password first: the unconfirmed state must not leak
	resp, err := svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "nope"})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.False(t, resp.EmailVerificationRequired)
	require.Equal(t, "Invalid email or password", resp.Message)

	resp, err = svc.Login(ctx, &types.LoginRequest{Email: "an@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.True(t, resp.EmailVerificationRequired)
	require.Empty(t, resp.Token)
}

// A sign-up that never opened its activation link is taken over, after the
// link's lifetime, by whoever registers the address again; a fresh one and
// a confirmed one still count as taken. Lookups are case-insensitive.
func TestRegisterTakesOverStaleUnverifiedAccount(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:register_stale?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.TenantMember{}, &types.AuthToken{}))
	svc := &userService{userRepo: repository.NewUserRepository(db), systemSettingSvc: &mailSettings{values: map[string]any{}}}
	ctx := context.Background()

	first, err := svc.Register(ctx, &types.RegisterRequest{Username: "first", Email: "an@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.Nil(t, first.EmailVerifiedAt)

	// fresh: still taken (even with another case)
	_, err = svc.Register(ctx, &types.RegisterRequest{Username: "second", Email: "An@Example.com", Password: "Passw0rd!"})
	require.ErrorIs(t, err, ErrUserEmailExists)

	// 2 days old and never confirmed: taken over, same id
	require.NoError(t, db.Model(&types.User{}).Where("id = ?", first.ID).Update("created_at", time.Now().Add(-48*time.Hour)).Error)
	require.NoError(t, db.Omit("tenant_id").Create(&types.User{ID: "other", Username: "taken", Email: "other@example.com", PasswordHash: "x", IsActive: true}).Error)
	_, err = svc.Register(ctx, &types.RegisterRequest{Username: "taken", Email: "an@example.com", Password: "Passw0rd!"})
	require.ErrorIs(t, err, ErrUserUsernameExists, "the new name must still be free")
	second, err := svc.Register(ctx, &types.RegisterRequest{Username: "second", Email: "an@example.com", Password: "NewPassw0rd!"})
	require.NoError(t, err)
	require.Equal(t, first.ID, second.ID)
	require.Equal(t, "second", second.Username)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(second.PasswordHash), []byte("NewPassw0rd!")))
	var count int64
	require.NoError(t, db.Model(&types.User{}).Count(&count).Error)
	require.Equal(t, int64(2), count)

	// confirmed: never taken over
	require.NoError(t, db.Model(&types.User{}).Where("id = ?", first.ID).Updates(map[string]any{"created_at": time.Now().Add(-48 * time.Hour), "email_verified_at": time.Now()}).Error)
	_, err = svc.Register(ctx, &types.RegisterRequest{Username: "third", Email: "an@example.com", Password: "Passw0rd!"})
	require.ErrorIs(t, err, ErrUserEmailExists)
}

// raceUserRepo runs `before` right before the takeover UPDATE: the row
// changes between Register's check and its write.
type raceUserRepo struct {
	interfaces.UserRepository
	before func()
}

func (r *raceUserRepo) TakeOverUnverifiedUser(ctx context.Context, u *types.User, readCreatedAt time.Time) (bool, error) {
	r.before()
	return r.UserRepository.TakeOverUnverifiedUser(ctx, u, readCreatedAt)
}

// The stale row is confirmed (or taken over by a parallel sign-up, or
// locked) after Register read it: the takeover writes nothing and the
// address counts as taken.
func TestRegisterTakeoverLosesRace(t *testing.T) {
	cases := map[string]func(db *gorm.DB, id string){
		"confirmed meanwhile": func(db *gorm.DB, id string) {
			require.NoError(t, db.Model(&types.User{}).Where("id = ?", id).Update("email_verified_at", time.Now()).Error)
		},
		"taken over meanwhile": func(db *gorm.DB, id string) {
			require.NoError(t, db.Model(&types.User{}).Where("id = ?", id).Update("created_at", time.Now()).Error)
		},
		"locked meanwhile": func(db *gorm.DB, id string) {
			require.NoError(t, db.Model(&types.User{}).Where("id = ?", id).Update("is_active", false).Error)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open("file:register_race_"+strings.ReplaceAll(name, " ", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
			require.NoError(t, err)
			require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.TenantMember{}, &types.AuthToken{}))
			repo := repository.NewUserRepository(db)
			ctx := context.Background()
			plain := &userService{userRepo: repo, systemSettingSvc: &mailSettings{values: map[string]any{}}}
			first, err := plain.Register(ctx, &types.RegisterRequest{Username: "first", Email: "an@example.com", Password: "Passw0rd!"})
			require.NoError(t, err)
			require.NoError(t, db.Model(&types.User{}).Where("id = ?", first.ID).Update("created_at", time.Now().Add(-48*time.Hour)).Error)

			racy := &userService{
				userRepo:         &raceUserRepo{UserRepository: repo, before: func() { change(db, first.ID) }},
				systemSettingSvc: &mailSettings{values: map[string]any{}},
			}
			_, err = racy.Register(ctx, &types.RegisterRequest{Username: "second", Email: "an@example.com", Password: "NewPassw0rd!"})
			require.ErrorIs(t, err, ErrUserEmailExists)

			var row types.User
			require.NoError(t, db.Where("id = ?", first.ID).Take(&row).Error)
			require.Equal(t, "first", row.Username, "nothing written")
			require.NoError(t, bcrypt.CompareHashAndPassword([]byte(row.PasswordHash), []byte("Passw0rd!")))
		})
	}
}

// The takeover is the new sign-up: its own terms consent is written by the
// conditional UPDATE and the address stays unconfirmed (only self-serve
// sign-ups take over; invites get the duplicate answer).
func TestRegisterTakeoverWritesConsentAndVerification(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:register_takeover_terms?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.TenantMember{}, &types.AuthToken{}))
	svc := &userService{userRepo: repository.NewUserRepository(db), systemSettingSvc: &mailSettings{values: map[string]any{}}}
	ctx := context.Background()

	first, err := svc.Register(ctx, &types.RegisterRequest{Username: "first", Email: "an@example.com", Password: "Passw0rd!"})
	require.NoError(t, err)
	require.NoError(t, db.Model(&types.User{}).Where("id = ?", first.ID).Update("created_at", time.Now().Add(-48*time.Hour)).Error)

	_, err = svc.Register(ctx, &types.RegisterRequest{Username: "second", Email: "an@example.com", Password: "Passw0rd!", AcceptTerms: true})
	require.NoError(t, err)
	var got types.User
	require.NoError(t, db.First(&got, "id = ?", first.ID).Error)
	require.NotNil(t, got.TermsAcceptedAt)
	require.Equal(t, types.TermsVersion, got.TermsVersion)
	require.Nil(t, got.EmailVerifiedAt)
	require.Equal(t, "second", got.Username)
}
