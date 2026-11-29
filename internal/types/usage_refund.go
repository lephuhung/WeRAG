package types

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"
)

// Refunds of paid orders (migration 000211).
//
// Policy (product owner, 29/11/2026): "Hoàn tiền thì sẽ hoàn theo tỉ lệ số
// token đã dùng, hệ thống tự tính, SuperAdmin duyệt, tuy nhiên tiền chuyển
// thì hệ thống không được xử lý nên sẽ treo 1 số tiền trên hệ thống, chờ
// người dùng chat và cung cấp thông tin để SuperAdmin chuyển và đổi trạng
// thái."
//
//   - The amount is computed by the system: paid × (1 − tokens used ÷
//     tokens included in what the order bought), floored to whole đồng,
//     never below 0 (UsageRefundBreakdown). It is recomputed when a
//     SuperAdmin approves and frozen then.
//   - Approval ends what the order bought at once (the package stops) and
//     the amount is HELD: the refund waits for the payout details the
//     requester gives in the refund thread (UsageRefundMessage).
//   - The system never moves money: a SuperAdmin transfers it outside and
//     marks the refund paid with the transfer reference.
//
// States: requested → awaiting_payout_info → paid; requested → rejected;
// requested → cancelled (requester withdraws, or a SuperAdmin);
// awaiting_payout_info → cancelled (SuperAdmin, with a reason: the money is
// no longer held, the package stays ended). One open refund (requested or
// awaiting_payout_info) per order.

const (
	UsageRefundRequested          = "requested"
	UsageRefundAwaitingPayoutInfo = "awaiting_payout_info"
	UsageRefundPaid               = "paid"
	UsageRefundRejected           = "rejected"
	UsageRefundCancelled          = "cancelled"

	// How approval takes back what the order bought.
	// UsageRefundEndNow: the order's time has started, the subscription is
	// cancelled at approval. UsageRefundEndRewind: a renewal paid ahead (its
	// time starts at the end of the time an earlier order paid): the
	// subscription goes back to that end, the earlier paid time is kept.
	UsageRefundEndNow    = "end_now"
	UsageRefundEndRewind = "rewind"

	// Who wrote a thread message.
	UsageRefundAuthorRequester = "requester"
	UsageRefundAuthorAdmin     = "admin"

	// UsageRefundMessageMaxRunes bounds one thread message.
	UsageRefundMessageMaxRunes = 4000
	// UsageRefundReasonMaxRunes bounds a request / rejection / cancel reason.
	UsageRefundReasonMaxRunes = 2000
)

// UsageRefundOpenStatuses: a refund in one of these blocks another for the
// same order.
var UsageRefundOpenStatuses = []string{UsageRefundRequested, UsageRefundAwaitingPayoutInfo}

// UsageRefundIsOpen reports whether status is an open refund status.
func UsageRefundIsOpen(status string) bool {
	return status == UsageRefundRequested || status == UsageRefundAwaitingPayoutInfo
}

// Reasons a refund cannot be computed (details.reason of the 409).
const (
	UsageRefundRefusedNotPaid     = "refund_order_not_paid"
	UsageRefundRefusedKind        = "refund_order_kind"
	UsageRefundRefusedNothingPaid = "refund_nothing_paid"
	UsageRefundRefusedNoSub       = "refund_package_not_active"
	UsageRefundRefusedNoQuota     = "refund_no_token_quota"
	UsageRefundRefusedLaterOrder  = "refund_later_order"
	UsageRefundRefusedPeriodOver  = "refund_period_over"
	UsageRefundRefusedOpen        = "refund_open"
	UsageRefundRefusedAlreadyPaid = "refund_already_refunded"
	UsageRefundRefusedState       = "refund_wrong_state"
	// UsageRefundRefusedLegacy: an order paid before orders recorded the
	// time they bought (period_starts_at): a SuperAdmin handles it by hand.
	UsageRefundRefusedLegacy = "refund_legacy_order"
	// UsageRefundRefusedLimit: UsageRefundMaxRequestsPerOrder reached.
	UsageRefundRefusedLimit = "refund_request_limit"
	// UsageRefundRefusedPayoutMissing: marking paid needs the bank, the
	// account number and the holder on file.
	UsageRefundRefusedPayoutMissing = "refund_payout_missing"
	// UsageRefundRefusedSelf: a SuperAdmin cannot approve a refund of their
	// own package (personal, or of a Tổ chức they administer).
	UsageRefundRefusedSelf = "refund_self_approval"
	// UsageRefundRefusedManual: add-on or seat orders the system cannot
	// split from the renewal (bought before the renewal's time started):
	// a SuperAdmin handles the refund by hand.
	UsageRefundRefusedManual = "refund_manual"
)

// UsageRefundMaxRequestsPerOrder bounds the refund requests of one order
// (rejected and withdrawn ones count).
const UsageRefundMaxRequestsPerOrder = 3

// UsageRefundPayoutRetentionDays: the payout details of a closed refund
// (paid, rejected, cancelled) are cleared this long after it closed; the
// amount and the transfer reference stay.
const UsageRefundPayoutRetentionDays = 30

// UsageRefundDependent is an add-on or seat order paid on the package after
// the refunded plan order: it is refunded with it, at the same ratio, since
// ending the package ends what it bought too. A seat order adds the tokens
// of its seats for its own time to the quota.
type UsageRefundDependent struct {
	OrderID        string `json:"order_id"`
	OrderCode      string `json:"order_code"`
	Kind           string `json:"kind"`
	PaidVND        int64  `json:"paid_vnd"`
	IncludedTokens int64  `json:"included_tokens"`
}

// UsageRefundBreakdown is how the amount was computed; the pages show it
// wherever the amount appears. Paid = TotalVND (transferred) + CreditVND
// (value of the replaced package's unused paid days, money paid earlier
// that this order took over). Tokens are the "tokens" metric the quota
// meter counts for the package (full prompt tokens, no cache discount),
// summed by Vietnam calendar day over [PeriodStartsAt, UsedUntil).
type UsageRefundBreakdown struct {
	OrderID   string `json:"order_id"`
	OrderCode string `json:"order_code"`
	PlanName  string `json:"plan_name"`
	PaidVND   int64  `json:"paid_vnd"`
	TotalVND  int64  `json:"total_vnd"`
	CreditVND int64  `json:"credit_vnd"`
	// KeptVND: a renewal paid ahead also paid for part of the current
	// period (seats added now, add-on time up to the current end); that part
	// stays in use and is not refunded (left out of PaidVND).
	KeptVND int64 `json:"kept_vnd,omitempty"`
	// Dependents: add-on and seat orders refunded with the plan order;
	// DependentsVND their paid sum (in PaidVND).
	Dependents    []UsageRefundDependent `json:"dependents,omitempty"`
	DependentsVND int64                  `json:"dependents_vnd,omitempty"`
	// The token quota: LimitTokens per LimitPeriod (month|day) × Periods
	// (months, or calendar days) × Units (seats in seat mode, else 1).
	LimitTokens    int64  `json:"limit_tokens"`
	LimitPeriod    string `json:"limit_period"`
	Periods        int64  `json:"periods"`
	Units          int64  `json:"units"`
	IncludedTokens int64  `json:"included_tokens"`
	UsedTokens     int64  `json:"used_tokens"`
	// CountedScope / CountedScopeID: the counters read (the Tổ chức for an
	// organization package, the person for a personal one), as the usage
	// guard counts them.
	CountedScope   string `json:"counted_scope"`
	CountedScopeID string `json:"-"`
	// CountedScopes: every counter scope summed (a personal package is
	// charged in the person's "user" counters and, in the public portal, in
	// their "guest" counters).
	CountedScopes []string `json:"counted_scopes,omitempty"`
	// UsedRatio = min(used, included) / included.
	UsedRatio      float64    `json:"used_ratio"`
	AmountVND      int64      `json:"amount_vnd"`
	PeriodStartsAt time.Time  `json:"period_starts_at"`
	PeriodEndsAt   time.Time  `json:"period_ends_at"`
	UsedUntil      time.Time  `json:"used_until"`
	EndMode        string     `json:"end_mode"`
	SubscriptionID string     `json:"subscription_id"`
	RewindTo       *time.Time `json:"rewind_to,omitempty"`
	// InvoiceIssued: a VAT invoice was marked issued for the order; an
	// adjustment invoice may be needed (not automated).
	InvoiceIssued bool      `json:"invoice_issued"`
	ComputedAt    time.Time `json:"computed_at"`
}

// Value implements driver.Valuer.
func (b UsageRefundBreakdown) Value() (driver.Value, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

// Scan implements sql.Scanner.
func (b *UsageRefundBreakdown) Scan(value interface{}) error {
	var raw []byte
	switch v := value.(type) {
	case nil:
		*b = UsageRefundBreakdown{}
		return nil
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return fmt.Errorf("unsupported type for UsageRefundBreakdown: %T", value)
	}
	if len(raw) == 0 {
		*b = UsageRefundBreakdown{}
		return nil
	}
	return json.Unmarshal(raw, b)
}

// UsageRefund is one row of usage_refunds.
type UsageRefund struct {
	ID         string `json:"id"          gorm:"primaryKey;type:varchar(36)"`
	RefundCode string `json:"refund_code" gorm:"type:varchar(24);uniqueIndex"`
	OrderID    string `json:"order_id"    gorm:"type:varchar(36);index"`
	OrderCode  string `json:"order_code"  gorm:"type:varchar(24)"`
	ScopeType  string `json:"scope_type"  gorm:"type:varchar(16)"`
	ScopeID    string `json:"scope_id"    gorm:"type:varchar(64)"`
	PlanName   string `json:"plan_name"   gorm:"type:varchar(128)"`
	Status     string `json:"status"      gorm:"type:varchar(24);index"`
	// RequestedBy is the person who opened it; ByAdmin when a SuperAdmin
	// opened it for the buyer.
	RequestedBy string `json:"requested_by" gorm:"type:varchar(36)"`
	ByAdmin     bool   `json:"by_admin"`
	Reason      string `json:"reason"       gorm:"type:text"`
	// AmountVND is the estimate while requested, the held amount once
	// approved (Breakdown as computed then).
	AmountVND int64                `json:"amount_vnd"`
	Breakdown UsageRefundBreakdown `json:"breakdown" gorm:"type:jsonb"`
	// The decision: approve (DecidedAt = when the money started to be held)
	// or reject (DecisionNote = the reason).
	DecidedBy    string     `json:"decided_by,omitempty"    gorm:"type:varchar(36)"`
	DecidedAt    *time.Time `json:"decided_at"`
	DecisionNote string     `json:"decision_note"           gorm:"type:text"`
	// Latest payout details the requester gave in the thread.
	PayoutBankName    string     `json:"payout_bank_name"    gorm:"type:varchar(128)"`
	PayoutAccountNo   string     `json:"payout_account_no"   gorm:"type:varchar(64)"`
	PayoutAccountName string     `json:"payout_account_name" gorm:"type:varchar(128)"`
	PayoutInfoAt      *time.Time `json:"payout_info_at"`
	// PayoutSetBy: who gave the payout details last.
	PayoutSetBy string `json:"payout_set_by,omitempty" gorm:"type:varchar(36)"`
	// The transfer made outside the system.
	PaidBy        string     `json:"paid_by,omitempty"   gorm:"type:varchar(36)"`
	PaidAt        *time.Time `json:"paid_at"`
	TransferRef   string     `json:"transfer_ref"        gorm:"type:varchar(128)"`
	TransferredAt *time.Time `json:"transferred_at"`
	PaidNote      string     `json:"paid_note"           gorm:"type:text"`
	CancelledBy   string     `json:"cancelled_by,omitempty" gorm:"type:varchar(36)"`
	CancelledAt   *time.Time `json:"cancelled_at"`
	CancelReason  string     `json:"cancel_reason"       gorm:"type:text"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// TableName returns the table name.
func (UsageRefund) TableName() string { return "usage_refunds" }

// UsageRefundMessage is one row of usage_refund_messages: the refund
// thread between the requester's side and the SuperAdmins. A requester's
// message may carry payout details.
type UsageRefundMessage struct {
	ID          string    `json:"id"           gorm:"primaryKey;type:varchar(36)"`
	RefundID    string    `json:"refund_id"    gorm:"type:varchar(36);index"`
	AuthorID    string    `json:"author_id"    gorm:"type:varchar(36)"`
	AuthorRole  string    `json:"author_role"  gorm:"type:varchar(16)"`
	AuthorName  string    `json:"author_name"  gorm:"-"`
	Body        string    `json:"body"         gorm:"type:text"`
	BankName    string    `json:"bank_name"    gorm:"type:varchar(128)"`
	AccountNo   string    `json:"account_no"   gorm:"type:varchar(64)"`
	AccountName string    `json:"account_name" gorm:"type:varchar(128)"`
	CreatedAt   time.Time `json:"created_at"`
}

// TableName returns the table name.
func (UsageRefundMessage) TableName() string { return "usage_refund_messages" }

// HasPayoutInfo reports whether the message gives an account to pay to.
func (m *UsageRefundMessage) HasPayoutInfo() bool {
	return m != nil && m.AccountNo != ""
}

// UsageRefundFilter narrows a refund listing (newest first).
type UsageRefundFilter struct {
	// Status: one status, or "open" (requested + awaiting_payout_info).
	Status    string
	ScopeType string
	ScopeID   string
	OrderID   string
	Limit     int
}

// UsageRefundView is a refund as the pages show it.
type UsageRefundView struct {
	*UsageRefund
	ScopeName string `json:"scope_name"`
	// HeldDays: whole days the amount has been held (approved, not paid).
	HeldDays int `json:"held_days"`
	// PayoutSetByName names PayoutSetBy.
	PayoutSetByName string                `json:"payout_set_by_name,omitempty"`
	Messages        []*UsageRefundMessage `json:"messages,omitempty"`
}

// UsageRefundSummary is the SuperAdmin dashboard of refunds.
type UsageRefundSummary struct {
	Requested int64 `json:"requested"`
	// Held: approved and not paid; HeldVND their sum.
	Held    int64 `json:"held"`
	HeldVND int64 `json:"held_vnd"`
	// OldestHeldAt: when the longest-held refund was approved.
	OldestHeldAt *time.Time `json:"oldest_held_at,omitempty"`
	// AwaitingAdmin: refunds a SuperAdmin has to act on (requested, or held
	// with payout details given): the badge count.
	AwaitingAdmin int64 `json:"awaiting_admin"`
}

// UsageRefundActor is who acts on a refund, from the request context.
type UsageRefundActor struct {
	UserID     string
	SuperAdmin bool
	// TenantID / TenantAdmin: the caller's current Tổ chức and whether they
	// administer it (an organization package is theirs to refund then).
	TenantID    uint64
	TenantAdmin bool
}

// UsageRefundRequest opens a refund.
type UsageRefundRequest struct {
	Reason string `json:"reason"`
}

// UsageRefundMessageInput is a thread message; the payout fields are
// optional (requester only).
type UsageRefundMessageInput struct {
	Body        string `json:"body"`
	BankName    string `json:"bank_name"`
	AccountNo   string `json:"account_no"`
	AccountName string `json:"account_name"`
}

// UsageRefundDecision is a rejection or cancellation reason.
type UsageRefundDecision struct {
	Reason string `json:"reason"`
}

// UsageRefundPayment records the transfer a SuperAdmin made.
type UsageRefundPayment struct {
	TransferRef string `json:"transfer_ref"`
	// TransferredAt: YYYY-MM-DD (Vietnam date) or RFC 3339; default now.
	TransferredAt string `json:"transferred_at"`
	Note          string `json:"note"`
}

// UsageRefundQuote answers "how much would a refund of this order be":
// the breakdown, or why it cannot be computed.
type UsageRefundQuote struct {
	Eligible  bool                  `json:"eligible"`
	Reason    string                `json:"reason,omitempty"`
	Message   string                `json:"message,omitempty"`
	Breakdown *UsageRefundBreakdown `json:"breakdown,omitempty"`
	// Open: the order's open refund, when there is one.
	Open *UsageRefund `json:"open,omitempty"`
}

// UserNotificationRefundUpdate: a refund of the person's (or their Tổ
// chức's) order changed state or got a SuperAdmin message (payload:
// UserNotificationRefundPayload).
const UserNotificationRefundUpdate = "refund_update"

// UserNotificationRefundPayload is the payload of refund_update.
type UserNotificationRefundPayload struct {
	RefundID   string `json:"refund_id"`
	RefundCode string `json:"refund_code"`
	OrderCode  string `json:"order_code"`
	Status     string `json:"status"`
	Event      string `json:"event"`
	AmountVND  int64  `json:"amount_vnd"`
	ScopeType  string `json:"scope_type"`
}

// Telegram alerts of refunds (SuperAdmins).
const (
	TelegramAlertRefundRequested = "refund_requested"
	TelegramAlertRefundMessage   = "refund_message"
)

// Audit actions of refunds (scope "billing", target usage_refund).
const (
	AuditActionRefundRequested AuditAction = "billing.refund_requested"
	AuditActionRefundApproved  AuditAction = "billing.refund_approved"
	AuditActionRefundRejected  AuditAction = "billing.refund_rejected"
	AuditActionRefundPaid      AuditAction = "billing.refund_paid"
	AuditActionRefundCancelled AuditAction = "billing.refund_cancelled"
	AuditActionRefundMessage   AuditAction = "billing.refund_message"
)
