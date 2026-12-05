package types

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Referrals ("Giới thiệu"; migration 000214).
//
// Every account has one referral code, created the first time it opens its
// referral page. A later account bound to the code — at sign-up
// (referral_code), or by entering it within referral.bind_days of its
// creation before it paid any order — is the referee; the code's owner the
// referrer. One referrer per account, never changed.
//
// When an order created by a referee is paid, the referrer earns a reward
// (referral.reward_percent of what the order transferred, capped by
// referral.reward_max_vnd; only the first order with referral.first_order_only,
// only within referral.window_days of the binding when set). The reward is a
// balance in VND that only pays the holder's own orders (no cash-out),
// up to referral.spend_max_percent of an order. Every movement is a row of
// referral_ledger; the balance is their sum.

// Settings (system settings registry, category "billing").
const (
	ReferralEnabledSettingKey         = "referral.enabled"
	ReferralRewardPercentSettingKey   = "referral.reward_percent"
	ReferralRewardMaxVNDSettingKey    = "referral.reward_max_vnd"
	ReferralFirstOrderOnlySettingKey  = "referral.first_order_only"
	ReferralWindowDaysSettingKey      = "referral.window_days"
	ReferralBindDaysSettingKey        = "referral.bind_days"
	ReferralSpendMaxPercentSettingKey = "referral.spend_max_percent"

	DefaultReferralRewardPercent   = 10
	DefaultReferralBindDays        = 30
	DefaultReferralSpendMaxPercent = 100
)

// Ledger kinds.
const (
	ReferralLedgerEarn     = "earn"
	ReferralLedgerReversal = "reversal"
	ReferralLedgerSpend    = "spend"
	ReferralLedgerRelease  = "release"
	ReferralLedgerAdjust   = "adjust"
)

// Binding sources.
const (
	ReferralSourceSignup = "signup"
	ReferralSourceManual = "manual"
)

// Refusal reasons (details.reason) of a binding, and of an order whose
// reward balance no longer covers what it uses.
const (
	ReferralReasonDisabled           = "referral_disabled"
	ReferralReasonCodeNotFound       = "code_not_found"
	ReferralReasonOwnCode            = "own_code"
	ReferralReasonAlreadyBound       = "already_bound"
	ReferralReasonHasPaidOrder       = "has_paid_order"
	ReferralReasonBindWindowPassed   = "bind_window_passed"
	ReferralReasonCycle              = "cycle"
	ReferralReasonRewardInsufficient = "reward_insufficient"
)

// UserNotificationReferralReward: the person earned a referral reward
// (payload: UserNotificationReferralRewardPayload).
const UserNotificationReferralReward = "referral_reward"

// UserNotificationReferralRewardPayload is the payload of referral_reward.
type UserNotificationReferralRewardPayload struct {
	AmountVND   int64  `json:"amount_vnd"`
	OrderCode   string `json:"order_code"`
	RefereeName string `json:"referee_name"`
}

// ReferralCodeLength is the length of a referral code (order-code alphabet).
const ReferralCodeLength = 8

// NormalizeReferralCode is how codes are stored and matched.
func NormalizeReferralCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// MaskReferralName shows the first 2 runes of a name and "***".
func MaskReferralName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "***"
	}
	if utf8.RuneCountInString(name) <= 2 {
		return name + "***"
	}
	r := []rune(name)
	return string(r[:2]) + "***"
}

// ReferralCode is one row of referral_codes.
type ReferralCode struct {
	UserID    string    `json:"user_id"    gorm:"primaryKey;type:varchar(36)"`
	Code      string    `json:"code"       gorm:"type:varchar(16);uniqueIndex"`
	CreatedAt time.Time `json:"created_at"`
}

// TableName returns the table name.
func (ReferralCode) TableName() string { return "referral_codes" }

// Referral is one row of referrals: who referred whom.
type Referral struct {
	RefereeUserID  string    `json:"referee_user_id"  gorm:"primaryKey;type:varchar(36)"`
	ReferrerUserID string    `json:"referrer_user_id" gorm:"type:varchar(36);index"`
	Code           string    `json:"code"             gorm:"type:varchar(16)"`
	Source         string    `json:"source"           gorm:"type:varchar(16)"`
	CreatedAt      time.Time `json:"created_at"`
}

// TableName returns the table name.
func (Referral) TableName() string { return "referrals" }

// ReferralLedgerEntry is one row of referral_ledger (amount signed).
type ReferralLedgerEntry struct {
	ID            string    `json:"id"              gorm:"primaryKey;type:varchar(36)"`
	UserID        string    `json:"user_id"         gorm:"type:varchar(36);index"`
	Kind          string    `json:"kind"            gorm:"type:varchar(16)"`
	AmountVND     int64     `json:"amount_vnd"`
	OrderID       *string   `json:"order_id"        gorm:"type:varchar(36)"`
	OrderCode     string    `json:"order_code"      gorm:"type:varchar(24)"`
	RefereeUserID *string   `json:"referee_user_id" gorm:"type:varchar(36)"`
	BaseVND       int64     `json:"base_vnd"`
	RatePercent   int       `json:"rate_percent"`
	Note          string    `json:"note"            gorm:"type:text"`
	CreatedBy     string    `json:"created_by"      gorm:"type:varchar(36)"`
	CreatedAt     time.Time `json:"created_at"`
}

// TableName returns the table name.
func (ReferralLedgerEntry) TableName() string { return "referral_ledger" }

// ReferralLedgerSums are a user's ledger sums: Balance = all rows; Earned =
// earn + reversal; Spent = −(spend + release).
type ReferralLedgerSums struct {
	BalanceVND int64
	EarnedVND  int64
	SpentVND   int64
}

// ReferralReferrer is who referred the caller (name masked).
type ReferralReferrer struct {
	Name    string    `json:"name"`
	BoundAt time.Time `json:"bound_at"`
}

// ReferralSummary is GET /me/referral.
type ReferralSummary struct {
	Enabled            bool              `json:"enabled"`
	Code               string            `json:"code"`
	RewardPercent      int64             `json:"reward_percent"`
	RewardMaxVND       int64             `json:"reward_max_vnd"`
	FirstOrderOnly     bool              `json:"first_order_only"`
	WindowDays         int64             `json:"window_days"`
	SpendMaxPercent    int64             `json:"spend_max_percent"`
	BalanceVND         int64             `json:"balance_vnd"`
	EarnedVND          int64             `json:"earned_vnd"`
	SpentVND           int64             `json:"spent_vnd"`
	RefereeCount       int64             `json:"referee_count"`
	PayingRefereeCount int64             `json:"paying_referee_count"`
	Referrer           *ReferralReferrer `json:"referrer"`
	CanBind            bool              `json:"can_bind"`
	BindBlockedReason  string            `json:"bind_blocked_reason"`
}

// ReferralLedgerItem is a ledger row as pages show it.
type ReferralLedgerItem struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	AmountVND   int64     `json:"amount_vnd"`
	OrderCode   string    `json:"order_code"`
	RefereeName string    `json:"referee_name"`
	BaseVND     int64     `json:"base_vnd"`
	RatePercent int       `json:"rate_percent"`
	Note        string    `json:"note"`
	CreatedAt   time.Time `json:"created_at"`
}

// ReferralLedgerPage is a page of ledger rows, newest first.
type ReferralLedgerPage struct {
	Items []ReferralLedgerItem `json:"items"`
	Total int64                `json:"total"`
}

// ReferralRefereeRow is a referee as the repository reads it.
type ReferralRefereeRow struct {
	RefereeUserID string
	JoinedAt      time.Time
	HasPaid       bool
	EarnedVND     int64
}

// ReferralRefereeItem is a referee as the referrer sees it.
type ReferralRefereeItem struct {
	Name      string    `json:"name"`
	JoinedAt  time.Time `json:"joined_at"`
	HasPaid   bool      `json:"has_paid"`
	EarnedVND int64     `json:"earned_vnd"`
}

// ReferralRefereePage is a page of referees, newest first.
type ReferralRefereePage struct {
	Items []ReferralRefereeItem `json:"items"`
	Total int64                 `json:"total"`
}

// ReferralAdminSummary is the totals of the SuperAdmin overview.
type ReferralAdminSummary struct {
	Referrers      int64 `json:"referrers"`
	Referees       int64 `json:"referees"`
	EarnedVND      int64 `json:"earned_vnd"`
	SpentVND       int64 `json:"spent_vnd"`
	OutstandingVND int64 `json:"outstanding_vnd"`
}

// ReferralAdminItem is one account of the SuperAdmin overview.
type ReferralAdminItem struct {
	UserID             string `json:"user_id"`
	Username           string `json:"username"`
	Email              string `json:"email"`
	Code               string `json:"code"`
	RefereeCount       int64  `json:"referee_count"`
	PayingRefereeCount int64  `json:"paying_referee_count"`
	EarnedVND          int64  `json:"earned_vnd"`
	SpentVND           int64  `json:"spent_vnd"`
	BalanceVND         int64  `json:"balance_vnd"`
}

// ReferralAdminPage is GET /system/admin/usage/referrals.
type ReferralAdminPage struct {
	Summary ReferralAdminSummary `json:"summary"`
	Items   []ReferralAdminItem  `json:"items"`
	Total   int64                `json:"total"`
}
