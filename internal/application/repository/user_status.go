package repository

import (
	"context"
	"errors"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	// ErrCannotDisableSelf rejects a SuperAdmin locking their own account.
	ErrCannotDisableSelf = errors.New("cannot lock your own account")
	// ErrLastActiveSystemAdmin rejects locking the only SuperAdmin who can
	// still sign in: the platform would be left without an administrator.
	ErrLastActiveSystemAdmin = errors.New("cannot lock the last active system administrator")
	// ErrActorNotActiveSystemAdmin rejects a change whose actor was locked
	// or lost the SuperAdmin role after the request was authenticated.
	ErrActorNotActiveSystemAdmin = errors.New("the acting account is no longer an active system administrator")
)

// lockForUpdate adds FOR UPDATE on dialects that have it (SQLite tests
// serialise writers anyway).
func lockForUpdate(tx *gorm.DB) *gorm.DB {
	switch tx.Dialector.Name() {
	case "postgres", "mysql":
		return tx.Clauses(clause.Locking{Strength: "UPDATE"})
	default:
		return tx
	}
}

// lockSystemAdmins locks every SuperAdmin row (locked ones included) in id
// order and checks that actorID is one of them and active. Every
// transaction that guards the "at least one active SuperAdmin" rule takes
// these locks first, in the same order, so two admins acting on each other
// at once queue up instead of deadlocking.
func lockSystemAdmins(tx *gorm.DB, actorID string) ([]types.User, error) {
	var admins []types.User
	if err := lockForUpdate(tx).Select("id", "is_active").
		Where("is_system_admin = ?", true).
		Order("id ASC").
		Find(&admins).Error; err != nil {
		return nil, err
	}
	for _, a := range admins {
		if a.ID == actorID && a.IsActive {
			return admins, nil
		}
	}
	return nil, ErrActorNotActiveSystemAdmin
}

func countActive(admins []types.User) int {
	n := 0
	for _, a := range admins {
		if a.IsActive {
			n++
		}
	}
	return n
}

// SetUserActive locks (active=false) or unlocks an account inside a
// transaction: the SuperAdmin rows are locked first (lockSystemAdmins, which
// also re-checks that the actor is still an active SuperAdmin), then the
// target row, so concurrent locks cannot both see "two active admins" and
// leave none. Locking also deletes the account's unused mailed links
// (activation, password reset).
//
// Returns the row after the write and whether it changed; an account that
// already has the requested state is returned unchanged (changed=false).
// Errors: ErrCannotDisableSelf, ErrLastActiveSystemAdmin,
// ErrActorNotActiveSystemAdmin, ErrUserNotFound.
func (r *userRepository) SetUserActive(ctx context.Context, userID, actorID string, active bool) (*types.User, bool, error) {
	if !active && userID == actorID {
		return nil, false, ErrCannotDisableSelf
	}
	var out *types.User
	changed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		admins, err := lockSystemAdmins(tx, actorID)
		if err != nil {
			return err
		}
		var user types.User
		if err := lockForUpdate(tx).Where("id = ?", userID).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if !active {
			// pending links die with the lock, also on a repeated lock
			if err := tx.Where("user_id = ? AND used_at IS NULL", userID).
				Delete(&types.UserEmailToken{}).Error; err != nil {
				return err
			}
		}
		if user.IsActive == active {
			out = &user
			return nil
		}
		if !active && user.IsSystemAdmin && countActive(admins) <= 1 {
			return ErrLastActiveSystemAdmin
		}
		now := time.Now()
		if err := tx.Model(&types.User{}).Where("id = ?", userID).
			UpdateColumns(map[string]any{"is_active": active, "updated_at": now}).Error; err != nil {
			return err
		}
		user.IsActive = active
		user.UpdatedAt = now
		out = &user
		changed = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, changed, nil
}

// MarkEmailVerified stamps email_verified_at on an account whose address is
// not confirmed yet. An already confirmed account is returned unchanged
// (changed=false); the conditional UPDATE keeps the first timestamp when
// two calls race.
func (r *userRepository) MarkEmailVerified(ctx context.Context, userID string, at time.Time) (*types.User, bool, error) {
	res := r.db.WithContext(ctx).Model(&types.User{}).
		Where("id = ? AND email_verified_at IS NULL", userID).
		UpdateColumns(map[string]any{"email_verified_at": at, "updated_at": at})
	if res.Error != nil {
		return nil, false, res.Error
	}
	user, err := r.GetUserByID(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	return user, res.RowsAffected > 0, nil
}
