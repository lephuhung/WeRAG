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
)

// SetUserActive locks (active=false) or unlocks an account inside a
// transaction. Like RevokeSystemAdmin it locks the target row and the
// active SuperAdmin rows before counting, so two concurrent locks cannot
// both see "two active admins" and leave none.
//
// Returns the row after the write and whether it changed; an account that
// already has the requested state is returned unchanged (changed=false).
// Errors: ErrCannotDisableSelf, ErrLastActiveSystemAdmin, ErrUserNotFound.
func (r *userRepository) SetUserActive(ctx context.Context, userID, actorID string, active bool) (*types.User, bool, error) {
	if !active && userID == actorID {
		return nil, false, ErrCannotDisableSelf
	}
	var out *types.User
	changed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locking := func(db *gorm.DB) *gorm.DB {
			switch tx.Dialector.Name() {
			case "postgres", "mysql":
				return db.Clauses(clause.Locking{Strength: "UPDATE"})
			default:
				return db
			}
		}
		var user types.User
		if err := locking(tx).Where("id = ?", userID).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}
			return err
		}
		if user.IsActive == active {
			out = &user
			return nil
		}
		if !active && user.IsSystemAdmin {
			var admins []types.User
			if err := locking(tx).Select("id").
				Where("is_system_admin = ? AND is_active = ?", true, true).
				Find(&admins).Error; err != nil {
				return err
			}
			if len(admins) <= 1 {
				return ErrLastActiveSystemAdmin
			}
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
