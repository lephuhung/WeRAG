package interfaces

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
)

// ReferralRepository persists referral_codes, referrals and referral_ledger
// (types/referral.go). It shares the transaction a caller put in ctx (the
// billing repository's InTransaction), so ledger rows commit with the order
// change they belong to.
type ReferralRepository interface {
	// InTransaction runs fn in a transaction (a savepoint inside one).
	InTransaction(ctx context.Context, fn func(ctx context.Context) error) error
	// LockUser serialises the balance changes of one user until the
	// transaction ends (a no-op outside Postgres).
	LockUser(ctx context.Context, userID string) error

	// GetCodeByUser / GetCodeByCode return nil, nil when there is none.
	GetCodeByUser(ctx context.Context, userID string) (*types.ReferralCode, error)
	GetCodeByCode(ctx context.Context, code string) (*types.ReferralCode, error)
	CreateCode(ctx context.Context, c *types.ReferralCode) error

	// GetReferral returns refereeID's binding, nil, nil when none.
	GetReferral(ctx context.Context, refereeID string) (*types.Referral, error)
	// CreateReferral inserts a binding; a second one for the same referee
	// fails with a unique violation.
	CreateReferral(ctx context.Context, r *types.Referral) error
	// HasPaidOrderCreatedBy: userID created an order now paid.
	HasPaidOrderCreatedBy(ctx context.Context, userID string) (bool, error)

	CreateEntry(ctx context.Context, e *types.ReferralLedgerEntry) error
	// GetOrderEntry returns the row of kind for orderID (earn/reversal are
	// unique per order), nil, nil when none.
	GetOrderEntry(ctx context.Context, orderID, kind string) (*types.ReferralLedgerEntry, error)
	// OrderHeld is the sum of the spend and release rows of orderID by
	// userID (−reward while held, 0 once released).
	OrderHeld(ctx context.Context, userID, orderID string) (int64, error)
	// HasEarnForReferee: an earn row names refereeID.
	HasEarnForReferee(ctx context.Context, refereeID string) (bool, error)
	Sums(ctx context.Context, userID string) (types.ReferralLedgerSums, error)
	// ListEntries pages userID's rows, newest first.
	ListEntries(ctx context.Context, userID string, offset, limit int) ([]*types.ReferralLedgerEntry, int64, error)

	// CountReferees counts referrerID's referees and those who paid an order.
	CountReferees(ctx context.Context, referrerID string) (total, paying int64, err error)
	// ListReferees pages referrerID's referees, newest first.
	ListReferees(ctx context.Context, referrerID string, offset, limit int) ([]types.ReferralRefereeRow, int64, error)

	// AdminSummary / AdminList: the SuperAdmin overview (accounts with a
	// referee or a ledger row, by earned desc; q matches username, email or
	// code).
	AdminSummary(ctx context.Context) (types.ReferralAdminSummary, error)
	AdminList(ctx context.Context, q string, offset, limit int) ([]types.ReferralAdminItem, int64, error)
}

// ReferralLedger is what billing and refunds need of referrals. Every
// method but NotifyEarned runs in the caller's transaction (ctx).
type ReferralLedger interface {
	// SpendableBalance is userID's balance, 0 when not positive.
	SpendableBalance(ctx context.Context, userID string) (int64, error)
	// SpendMaxPercent is referral.spend_max_percent (0–100).
	SpendMaxPercent(ctx context.Context) int64
	// HoldForOrder takes o.RewardVND from o.CreatedBy's balance (a spend
	// row) unless the order already holds it; under the user lock, refused
	// (409, reason reward_insufficient) when the balance no longer covers it.
	HoldForOrder(ctx context.Context, o *types.UsageOrder) error
	// ReleaseForOrder gives back what the order holds (a release row).
	ReleaseForOrder(ctx context.Context, o *types.UsageOrder) error
	// EarnForOrder credits the referrer of o's creator for the paid order
	// when the rules allow, in a savepoint; a failure is logged and never
	// returned. The new row (nil when none) is for NotifyEarned.
	EarnForOrder(ctx context.Context, o *types.UsageOrder) *types.ReferralLedgerEntry
	// NotifyEarned tells the referrer (in-app notification), best-effort;
	// call it after the transaction committed.
	NotifyEarned(ctx context.Context, e *types.ReferralLedgerEntry)
	// ReverseForOrder takes back the reward earned on a refunded order
	// (once).
	ReverseForOrder(ctx context.Context, o *types.UsageOrder) error
}

// ReferralService serves the referral pages, the sign-up binding and the
// SuperAdmin side, and is the billing's ReferralLedger.
type ReferralService interface {
	ReferralLedger
	// CheckCode: the code exists and binding is enabled.
	CheckCode(ctx context.Context, code string) bool
	// BindAtSignup binds a new account to code; never fails (logged).
	BindAtSignup(ctx context.Context, userID, code string)
	// Bind binds an existing account (refusals carry details.reason).
	Bind(ctx context.Context, userID, code string) (*types.ReferralSummary, error)
	// Summary is the caller's referral page (the code is created when
	// missing).
	Summary(ctx context.Context, userID string) (*types.ReferralSummary, error)
	// Ledger pages userID's ledger; unmasked shows referee usernames whole
	// (SuperAdmin).
	Ledger(ctx context.Context, userID string, page, pageSize int, unmasked bool) (*types.ReferralLedgerPage, error)
	Referees(ctx context.Context, userID string, page, pageSize int) (*types.ReferralRefereePage, error)
	AdminList(ctx context.Context, q string, page, pageSize int) (*types.ReferralAdminPage, error)
	// Adjust adds a manual ±amount row by adminID; returns the new balance.
	Adjust(ctx context.Context, userID string, amountVND int64, note, adminID string) (int64, error)
}
