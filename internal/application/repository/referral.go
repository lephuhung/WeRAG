package repository

import (
	"context"
	"strings"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type referralRepository struct {
	db *gorm.DB
}

// NewReferralRepository constructs the repo against db.
func NewReferralRepository(db *gorm.DB) interfaces.ReferralRepository {
	return &referralRepository{db: db}
}

func (r *referralRepository) conn(ctx context.Context) *gorm.DB {
	return connFromContext(ctx, r.db)
}

// InTransaction shares the transaction of ctx (the billing repository's):
// inside one it is a savepoint.
func (r *referralRepository) InTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return runInTransaction(ctx, r.db, fn)
}

// LockUser takes a per-user advisory lock until the transaction ends. Unit
// tests run on SQLite, which has no advisory locks (one writer at a time).
func (r *referralRepository) LockUser(ctx context.Context, userID string) error {
	db := r.conn(ctx)
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	return db.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "referral-user:"+userID).Error
}

func (r *referralRepository) GetCodeByUser(ctx context.Context, userID string) (*types.ReferralCode, error) {
	var rows []*types.ReferralCode
	if err := r.conn(ctx).Where("user_id = ?", userID).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (r *referralRepository) GetCodeByCode(ctx context.Context, code string) (*types.ReferralCode, error) {
	var rows []*types.ReferralCode
	if err := r.conn(ctx).Where("code = ?", code).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (r *referralRepository) CreateCode(ctx context.Context, c *types.ReferralCode) error {
	return r.conn(ctx).Create(c).Error
}

func (r *referralRepository) GetReferral(ctx context.Context, refereeID string) (*types.Referral, error) {
	var rows []*types.Referral
	if err := r.conn(ctx).Where("referee_user_id = ?", refereeID).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (r *referralRepository) CreateReferral(ctx context.Context, x *types.Referral) error {
	return r.conn(ctx).Create(x).Error
}

func (r *referralRepository) HasPaidOrderCreatedBy(ctx context.Context, userID string) (bool, error) {
	var n int64
	err := r.conn(ctx).Model(&types.UsageOrder{}).
		Where("created_by = ? AND status = ?", userID, types.UsageOrderPaid).Limit(1).Count(&n).Error
	return n > 0, err
}

func (r *referralRepository) CreateEntry(ctx context.Context, e *types.ReferralLedgerEntry) error {
	return r.conn(ctx).Create(e).Error
}

func (r *referralRepository) GetOrderEntry(ctx context.Context, orderID, kind string) (*types.ReferralLedgerEntry, error) {
	var rows []*types.ReferralLedgerEntry
	if err := r.conn(ctx).Where("order_id = ? AND kind = ?", orderID, kind).Order("created_at DESC").
		Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (r *referralRepository) OrderHeld(ctx context.Context, userID, orderID string) (int64, error) {
	var sum int64
	err := r.conn(ctx).Model(&types.ReferralLedgerEntry{}).Select("COALESCE(SUM(amount_vnd), 0)").
		Where("user_id = ? AND order_id = ? AND kind IN ?", userID, orderID,
			[]string{types.ReferralLedgerSpend, types.ReferralLedgerRelease}).
		Scan(&sum).Error
	return sum, err
}

func (r *referralRepository) HasEarnForReferee(ctx context.Context, refereeID string) (bool, error) {
	var n int64
	err := r.conn(ctx).Model(&types.ReferralLedgerEntry{}).
		// an earn taken back by a refund does not use up the "first order"
		Where("referee_user_id = ? AND kind = ? AND NOT EXISTS (SELECT 1 FROM referral_ledger x "+
			"WHERE x.order_id = referral_ledger.order_id AND x.kind = ?)",
			refereeID, types.ReferralLedgerEarn, types.ReferralLedgerReversal).Limit(1).Count(&n).Error
	return n > 0, err
}

func (r *referralRepository) Sums(ctx context.Context, userID string) (types.ReferralLedgerSums, error) {
	var row struct {
		Balance int64
		Earned  int64
		Spent   int64
	}
	err := r.conn(ctx).Model(&types.ReferralLedgerEntry{}).
		Select("COALESCE(SUM(amount_vnd), 0) AS balance, "+
			"COALESCE(SUM(CASE WHEN kind IN ('earn', 'reversal') THEN amount_vnd ELSE 0 END), 0) AS earned, "+
			"COALESCE(-SUM(CASE WHEN kind IN ('spend', 'release') THEN amount_vnd ELSE 0 END), 0) AS spent").
		Where("user_id = ?", userID).Scan(&row).Error
	return types.ReferralLedgerSums{BalanceVND: row.Balance, EarnedVND: row.Earned, SpentVND: row.Spent}, err
}

func (r *referralRepository) ListEntries(
	ctx context.Context, userID string, offset, limit int,
) ([]*types.ReferralLedgerEntry, int64, error) {
	q := r.conn(ctx).Model(&types.ReferralLedgerEntry{}).Where("user_id = ?", userID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []*types.ReferralLedgerEntry
	err := q.Order("created_at DESC").Order("id DESC").Offset(offset).Limit(limit).Find(&out).Error
	return out, total, err
}

// paidOrderOf is true when the referee r created an order now paid.
const referralPaidOrderOf = "EXISTS (SELECT 1 FROM usage_orders o WHERE o.created_by = r.referee_user_id AND o.status = 'paid')"

func (r *referralRepository) CountReferees(ctx context.Context, referrerID string) (int64, int64, error) {
	var row struct {
		Total  int64
		Paying int64
	}
	err := r.conn(ctx).Raw("SELECT COUNT(*) AS total, COALESCE(SUM(CASE WHEN "+referralPaidOrderOf+
		" THEN 1 ELSE 0 END), 0) AS paying FROM referrals r WHERE r.referrer_user_id = ?", referrerID).
		Scan(&row).Error
	return row.Total, row.Paying, err
}

func (r *referralRepository) ListReferees(
	ctx context.Context, referrerID string, offset, limit int,
) ([]types.ReferralRefereeRow, int64, error) {
	var total int64
	if err := r.conn(ctx).Model(&types.Referral{}).Where("referrer_user_id = ?", referrerID).
		Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []types.ReferralRefereeRow
	err := r.conn(ctx).Raw("SELECT r.referee_user_id AS referee_user_id, r.created_at AS joined_at, "+
		"CASE WHEN "+referralPaidOrderOf+" THEN 1 ELSE 0 END AS has_paid, "+
		"(SELECT COALESCE(SUM(l.amount_vnd), 0) FROM referral_ledger l WHERE l.user_id = r.referrer_user_id "+
		"AND l.referee_user_id = r.referee_user_id AND l.kind IN ('earn', 'reversal')) AS earned_vnd "+
		"FROM referrals r WHERE r.referrer_user_id = ? ORDER BY r.created_at DESC, r.referee_user_id LIMIT ? OFFSET ?",
		referrerID, limit, offset).Scan(&rows).Error
	return rows, total, err
}

func (r *referralRepository) AdminSummary(ctx context.Context) (types.ReferralAdminSummary, error) {
	var s types.ReferralAdminSummary
	db := r.conn(ctx)
	if err := db.Raw("SELECT COUNT(DISTINCT referrer_user_id) AS referrers, COUNT(*) AS referees FROM referrals").
		Scan(&s).Error; err != nil {
		return s, err
	}
	var row struct {
		Earned      int64
		Spent       int64
		Outstanding int64
	}
	err := db.Raw("SELECT " +
		"COALESCE(SUM(CASE WHEN kind IN ('earn', 'reversal') THEN amount_vnd ELSE 0 END), 0) AS earned, " +
		"COALESCE(-SUM(CASE WHEN kind IN ('spend', 'release') THEN amount_vnd ELSE 0 END), 0) AS spent, " +
		"(SELECT COALESCE(SUM(b), 0) FROM (SELECT SUM(amount_vnd) AS b FROM referral_ledger GROUP BY user_id) t WHERE b > 0) AS outstanding " +
		"FROM referral_ledger").Scan(&row).Error
	s.EarnedVND, s.SpentVND, s.OutstandingVND = row.Earned, row.Spent, row.Outstanding
	return s, err
}

const referralAdminBase = "WITH acc AS (SELECT referrer_user_id AS user_id FROM referrals " +
	"UNION SELECT user_id FROM referral_ledger), " +
	"ref_rows AS (SELECT acc.user_id AS user_id, COALESCE(u.username, '') AS username, COALESCE(u.email, '') AS email, " +
	"COALESCE(c.code, '') AS code, " +
	"(SELECT COUNT(*) FROM referrals r WHERE r.referrer_user_id = acc.user_id) AS referee_count, " +
	"(SELECT COUNT(*) FROM referrals r WHERE r.referrer_user_id = acc.user_id AND " + referralPaidOrderOf + ") AS paying_referee_count, " +
	"(SELECT COALESCE(SUM(l.amount_vnd), 0) FROM referral_ledger l WHERE l.user_id = acc.user_id AND l.kind IN ('earn', 'reversal')) AS earned_vnd, " +
	"(SELECT COALESCE(-SUM(l.amount_vnd), 0) FROM referral_ledger l WHERE l.user_id = acc.user_id AND l.kind IN ('spend', 'release')) AS spent_vnd, " +
	"(SELECT COALESCE(SUM(l.amount_vnd), 0) FROM referral_ledger l WHERE l.user_id = acc.user_id) AS balance_vnd " +
	"FROM acc LEFT JOIN users u ON u.id = acc.user_id LEFT JOIN referral_codes c ON c.user_id = acc.user_id) "

func (r *referralRepository) AdminList(
	ctx context.Context, q string, offset, limit int,
) ([]types.ReferralAdminItem, int64, error) {
	where := ""
	var args []any
	if q = strings.ToLower(strings.TrimSpace(q)); q != "" {
		like := "%" + strings.NewReplacer("%", "", "_", "").Replace(q) + "%"
		where = "WHERE LOWER(username) LIKE ? OR LOWER(email) LIKE ? OR LOWER(code) LIKE ? "
		args = []any{like, like, like}
	}
	var total int64
	if err := r.conn(ctx).Raw(referralAdminBase+"SELECT COUNT(*) FROM ref_rows "+where, args...).
		Scan(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []types.ReferralAdminItem
	err := r.conn(ctx).Raw(referralAdminBase+"SELECT * FROM ref_rows "+where+
		"ORDER BY earned_vnd DESC, user_id LIMIT ? OFFSET ?", append(args, limit, offset)...).Scan(&items).Error
	return items, total, err
}
