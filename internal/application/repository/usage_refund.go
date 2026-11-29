package repository

import (
	"context"
	"errors"
	"regexp"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type usageRefundRepository struct {
	db *gorm.DB
}

// NewUsageRefundRepository constructs the repo against db.
func NewUsageRefundRepository(db *gorm.DB) interfaces.UsageRefundRepository {
	return &usageRefundRepository{db: db}
}

func (r *usageRefundRepository) conn(ctx context.Context) *gorm.DB {
	return connFromContext(ctx, r.db)
}

func (r *usageRefundRepository) InTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return runInTransaction(ctx, r.db, fn)
}

// LockScope takes the advisory lock the billing repository's LockScope
// takes, so an approval and an order confirmation of the same scope never
// run together. Unit tests run on SQLite, which has no advisory locks (and
// one writer at a time anyway).
func (r *usageRefundRepository) LockScope(ctx context.Context, scopeType, scopeID string) error {
	db := r.conn(ctx)
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	return db.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
		"usage-scope:"+scopeType+":"+scopeID).Error
}

func (r *usageRefundRepository) Create(ctx context.Context, x *types.UsageRefund) error {
	return r.conn(ctx).Create(x).Error
}

func (r *usageRefundRepository) Get(ctx context.Context, id string) (*types.UsageRefund, error) {
	var x types.UsageRefund
	if err := r.conn(ctx).Where("id = ?", id).First(&x).Error; err != nil {
		return nil, err
	}
	return &x, nil
}

func (r *usageRefundRepository) GetForUpdate(ctx context.Context, id string) (*types.UsageRefund, error) {
	db := r.conn(ctx)
	if db.Dialector.Name() == "postgres" {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var x types.UsageRefund
	if err := db.Where("id = ?", id).First(&x).Error; err != nil {
		return nil, err
	}
	return &x, nil
}

func (r *usageRefundRepository) OpenForOrder(ctx context.Context, orderID string) (*types.UsageRefund, error) {
	var x types.UsageRefund
	err := r.conn(ctx).Where("order_id = ? AND status IN ?", orderID, types.UsageRefundOpenStatuses).
		Order("created_at DESC").First(&x).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &x, nil
}

func (r *usageRefundRepository) PaidForOrder(ctx context.Context, orderID string) (bool, error) {
	var n int64
	err := r.conn(ctx).Model(&types.UsageRefund{}).
		Where("order_id = ? AND decided_at IS NOT NULL AND status IN ?", orderID,
			[]string{types.UsageRefundAwaitingPayoutInfo, types.UsageRefundPaid, types.UsageRefundCancelled}).
		Count(&n).Error
	return n > 0, err
}

func (r *usageRefundRepository) List(ctx context.Context, f types.UsageRefundFilter) ([]*types.UsageRefund, error) {
	q := r.conn(ctx).Order("created_at DESC")
	switch f.Status {
	case "":
	case "open":
		q = q.Where("status IN ?", types.UsageRefundOpenStatuses)
	default:
		q = q.Where("status = ?", f.Status)
	}
	if f.ScopeType != "" {
		q = q.Where("scope_type = ? AND scope_id = ?", f.ScopeType, f.ScopeID)
	}
	if f.OrderID != "" {
		q = q.Where("order_id = ?", f.OrderID)
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	var out []*types.UsageRefund
	if err := q.Limit(limit).Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *usageRefundRepository) Update(ctx context.Context, x *types.UsageRefund) error {
	return r.conn(ctx).Save(x).Error
}

func (r *usageRefundRepository) Summary(ctx context.Context) (*types.UsageRefundSummary, error) {
	out := &types.UsageRefundSummary{}
	db := r.conn(ctx)
	if err := db.Model(&types.UsageRefund{}).Where("status = ?", types.UsageRefundRequested).
		Count(&out.Requested).Error; err != nil {
		return nil, err
	}
	var held []*types.UsageRefund
	if err := db.Select("id", "amount_vnd", "decided_at", "payout_info_at").
		Where("status = ?", types.UsageRefundAwaitingPayoutInfo).Find(&held).Error; err != nil {
		return nil, err
	}
	out.Held = int64(len(held))
	out.AwaitingAdmin = out.Requested
	for _, h := range held {
		out.HeldVND += h.AmountVND
		if h.PayoutInfoAt != nil {
			out.AwaitingAdmin++
		}
		if h.DecidedAt != nil && (out.OldestHeldAt == nil || h.DecidedAt.Before(*out.OldestHeldAt)) {
			at := *h.DecidedAt
			out.OldestHeldAt = &at
		}
	}
	return out, nil
}

func (r *usageRefundRepository) AddMessage(ctx context.Context, m *types.UsageRefundMessage) error {
	return r.conn(ctx).Create(m).Error
}

func (r *usageRefundRepository) ListMessages(ctx context.Context, refundID string) ([]*types.UsageRefundMessage, error) {
	var out []*types.UsageRefundMessage
	if err := r.conn(ctx).Where("refund_id = ?", refundID).Order("created_at, id").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *usageRefundRepository) SumDayTokens(
	ctx context.Context, scopeTypes []string, scopeID, fromDay, toDay string,
) (int64, error) {
	if fromDay > toDay || len(scopeTypes) == 0 {
		return 0, nil
	}
	var sum int64
	// day keys only (YYYY-MM-DD): month keys (YYYY-MM) sort inside a range
	// of days too
	err := r.conn(ctx).Model(&types.UsageCounter{}).
		Select("COALESCE(SUM(value), 0)").
		Where("scope_type IN ? AND scope_id = ? AND metric = ? AND LENGTH(period_key) = 10 AND period_key >= ? AND period_key <= ?",
			scopeTypes, scopeID, types.UsageMetricTokens, fromDay, toDay).
		Scan(&sum).Error
	return sum, err
}

func (r *usageRefundRepository) PaidOrdersOfSubscription(ctx context.Context, subscriptionID string) ([]*types.UsageOrder, error) {
	var out []*types.UsageOrder
	err := r.conn(ctx).Where("status = ? AND refunded_at IS NULL AND (subscription_id = ? OR target_subscription_id = ?)",
		types.UsageOrderPaid, subscriptionID, subscriptionID).
		Order("paid_at, created_at").Find(&out).Error
	return out, err
}

func (r *usageRefundRepository) CountForOrder(ctx context.Context, orderID string) (int64, error) {
	var n int64
	err := r.conn(ctx).Model(&types.UsageRefund{}).Where("order_id = ?", orderID).Count(&n).Error
	return n, err
}

func (r *usageRefundRepository) PurgeClosedPayout(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := runInTransaction(ctx, r.db, func(ctx context.Context) error {
		db := r.conn(ctx)
		closed := db.Model(&types.UsageRefund{}).Select("id").
			Where("status IN ? AND updated_at < ?",
				[]string{types.UsageRefundPaid, types.UsageRefundRejected, types.UsageRefundCancelled}, before)
		if err := db.Model(&types.UsageRefundMessage{}).
			Where("refund_id IN (?) AND (bank_name <> '' OR account_no <> '' OR account_name <> '')", closed).
			Updates(map[string]any{"bank_name": "", "account_no": "", "account_name": ""}).Error; err != nil {
			return err
		}
		// account numbers typed into the text of a message go too
		var msgs []*types.UsageRefundMessage
		if err := db.Select("id", "body").Where("refund_id IN (?) AND body <> ''", closed).Find(&msgs).Error; err != nil {
			return err
		}
		for _, m := range msgs {
			if masked := MaskAccountNumbers(m.Body); masked != m.Body {
				if err := db.Model(&types.UsageRefundMessage{}).Where("id = ?", m.ID).
					UpdateColumn("body", masked).Error; err != nil {
					return err
				}
			}
		}
		// updated_at is left alone: it dates the closing
		res := db.Model(&types.UsageRefund{}).
			Where("status IN ? AND updated_at < ? AND (payout_bank_name <> '' OR payout_account_no <> '' OR payout_account_name <> '')",
				[]string{types.UsageRefundPaid, types.UsageRefundRejected, types.UsageRefundCancelled}, before).
			UpdateColumns(map[string]any{"payout_bank_name": "", "payout_account_no": "", "payout_account_name": ""})
		n = res.RowsAffected
		return res.Error
	})
	return n, err
}

func (r *usageRefundRepository) CapAddonEnds(ctx context.Context, subscriptionID string, end time.Time) error {
	return r.conn(ctx).Model(&types.UsageSubscriptionAddon{}).
		Where("subscription_id = ? AND ends_at > ?", subscriptionID, end).
		Update("ends_at", end).Error
}

// accountNumberRe: 8 digits or more, single spaces, dots or dashes between
// them allowed (how account numbers are typed).
var accountNumberRe = regexp.MustCompile(`\d(?:[ .\-]?\d){7,}`)

// MaskAccountNumbers hides what looks like an account number in text.
func MaskAccountNumbers(text string) string {
	return accountNumberRe.ReplaceAllString(text, "[đã ẩn]")
}
