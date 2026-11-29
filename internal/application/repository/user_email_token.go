package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type userEmailTokenRepository struct {
	db *gorm.DB
}

// NewUserEmailTokenRepository creates the repository of the mailed one-time
// links (sign-up activation, password reset).
func NewUserEmailTokenRepository(db *gorm.DB) interfaces.UserEmailTokenRepository {
	return &userEmailTokenRepository{db: db}
}

// Create inserts t after deleting the unused tokens of the same user and
// purpose: only the latest mail works.
func (r *userEmailTokenRepository) Create(ctx context.Context, t *types.UserEmailToken) error {
	if t == nil || t.UserID == "" || t.Purpose == "" || t.TokenHash == "" {
		return errors.New("email token: user, purpose and hash are required")
	}
	if t.ID == "" {
		t.ID = uuid.NewString()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND purpose = ? AND used_at IS NULL", t.UserID, t.Purpose).
			Delete(&types.UserEmailToken{}).Error; err != nil {
			return err
		}
		return tx.Create(t).Error
	})
}

// LatestCreatedAt returns when the last still-unused token of this user and
// purpose was made; zero when none (a spent link does not delay the next).
func (r *userEmailTokenRepository) LatestCreatedAt(ctx context.Context, userID, purpose string) (time.Time, error) {
	var row types.UserEmailToken
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND purpose = ? AND used_at IS NULL", userID, purpose).
		Order("created_at DESC").Limit(1).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return row.CreatedAt, nil
}

// FindByHash returns the token of this hash and purpose, or nil.
func (r *userEmailTokenRepository) FindByHash(ctx context.Context, purpose, tokenHash string) (*types.UserEmailToken, error) {
	var row types.UserEmailToken
	err := r.db.WithContext(ctx).Where("purpose = ? AND token_hash = ?", purpose, tokenHash).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// MarkUsed sets used_at once; false when the row was already used or is gone.
func (r *userEmailTokenRepository) MarkUsed(ctx context.Context, id string, at time.Time) (bool, error) {
	res := r.db.WithContext(ctx).Model(&types.UserEmailToken{}).
		Where("id = ? AND used_at IS NULL", id).Update("used_at", at)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// DeleteExpired removes tokens that expired before `before`.
func (r *userEmailTokenRepository) DeleteExpired(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Where("expires_at < ?", before).Delete(&types.UserEmailToken{})
	return res.RowsAffected, res.Error
}

// DeleteUnused removes every unused token of the user.
func (r *userEmailTokenRepository) DeleteUnused(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).Where("user_id = ? AND used_at IS NULL", userID).Delete(&types.UserEmailToken{}).Error
}

// LatestUnused returns the newest unused token of this user and purpose, or nil.
func (r *userEmailTokenRepository) LatestUnused(ctx context.Context, userID, purpose string) (*types.UserEmailToken, error) {
	var row types.UserEmailToken
	err := r.db.WithContext(ctx).Where("user_id = ? AND purpose = ? AND used_at IS NULL", userID, purpose).
		Order("created_at DESC").Limit(1).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}
