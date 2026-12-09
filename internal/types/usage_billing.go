package types

import (
	"strings"
	"time"
)

// Usage packages, billing: promo codes and orders.
//
// A buyer (a Tenant Admin for the organization, anyone for themselves) picks
// a plan, a number of months and, in seat mode, a number of seats, may
// apply a promo code and gets a quote. Creating the order freezes the
// quote; the buyer pays by bank transfer with the order code as transfer
// content (shown as a VietQR code when the bank account is configured).
// SuperAdmin confirms the payment, which creates the subscription or
// extends the current one. Free orders (total 0) confirm themselves.

const (
	UsagePromoPercent = "percent"
	UsagePromoAmount  = "amount"

	UsageOrderPending   = "pending"
	UsageOrderPaid      = "paid"
	UsageOrderCancelled = "cancelled"
	UsageOrderExpired   = "expired"

	UsagePaymentBankTransfer = "bank_transfer"

	// Bank account that receives transfers (VietQR needs the bank BIN and
	// the account number). Billing is "enabled" once the account number
	// is set; until then the purchase page only shows the plans.
	BillingBankBINSettingKey         = "billing.bank_bin"
	BillingBankNameSettingKey        = "billing.bank_name"
	BillingBankAccountNoSettingKey   = "billing.bank_account_no"
	BillingBankAccountNameSettingKey = "billing.bank_account_name"
	// BillingOrderTTLMinutesSettingKey: pending orders expire after this
	// many minutes (DefaultBillingOrderTTLMinutes; 0 = never). It replaced
	// billing.order_ttl_hours (72) on 2026-11-26: a transfer by QR takes
	// minutes, and an order kept open for days blocks the next one.
	BillingOrderTTLMinutesSettingKey = "billing.order_ttl_minutes"
	// BillingContactSettingKey: free text shown on the payment page.
	BillingContactSettingKey = "billing.contact"
	// The seller as receipts print it: legal name, tax code (mã số thuế)
	// and address; each is left out while empty.
	BillingSellerNameSettingKey    = "billing.seller_name"
	BillingSellerTaxCodeSettingKey = "billing.seller_tax_code"
	BillingSellerAddressSettingKey = "billing.seller_address"
)

// UsagePromoCode is one row of usage_promo_codes.
type UsagePromoCode struct {
	ID            string      `json:"id"             gorm:"primaryKey;type:varchar(36)"`
	Code          string      `json:"code"           gorm:"type:varchar(32);uniqueIndex"`
	Name          string      `json:"name"           gorm:"type:varchar(128)"`
	DiscountType  string      `json:"discount_type"  gorm:"type:varchar(16);default:'percent'"`
	DiscountValue int64       `json:"discount_value"`
	PlanIDs       StringArray `json:"plan_ids"       gorm:"type:jsonb"`
	MaxUses       int         `json:"max_uses"`
	UsedCount     int         `json:"used_count"`
	StartsAt      time.Time   `json:"starts_at"`
	EndsAt        *time.Time  `json:"ends_at"`
	IsActive      bool        `json:"is_active"      gorm:"default:true"`
	Note          string      `json:"note"           gorm:"type:text"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

// TableName returns the table name.
func (UsagePromoCode) TableName() string { return "usage_promo_codes" }

// NormalizeUsagePromoCode is how codes are stored and matched.
func NormalizeUsagePromoCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// AppliesTo reports whether the promo may be used for plan at t; reason
// is a stable label for the UI when it may not.
func (p *UsagePromoCode) AppliesTo(planID string, t time.Time) (ok bool, reason string) {
	switch {
	case p == nil:
		return false, "promo_not_found"
	case !p.IsActive:
		return false, "promo_inactive"
	case !p.StartsAt.IsZero() && t.Before(p.StartsAt):
		return false, "promo_not_started"
	case p.EndsAt != nil && !t.Before(*p.EndsAt):
		return false, "promo_expired"
	case p.MaxUses > 0 && p.UsedCount >= p.MaxUses:
		return false, "promo_exhausted"
	}
	if len(p.PlanIDs) > 0 {
		found := false
		for _, id := range p.PlanIDs {
			if id == planID {
				found = true
				break
			}
		}
		if !found {
			return false, "promo_wrong_plan"
		}
	}
	return true, ""
}

// Discount returns how much the promo takes off subtotal.
func (p *UsagePromoCode) Discount(subtotal int64) int64 {
	if p == nil || subtotal <= 0 {
		return 0
	}
	var d int64
	switch p.DiscountType {
	case UsagePromoPercent:
		d = subtotal * p.DiscountValue / 100
	case UsagePromoAmount:
		d = p.DiscountValue
	}
	if d < 0 {
		d = 0
	}
	if d > subtotal {
		d = subtotal
	}
	return d
}

// UsageOrder is one row of usage_orders: a quote frozen when the buyer
// committed, then paid/cancelled/expired.
type UsageOrder struct {
	ID        string `json:"id"              gorm:"primaryKey;type:varchar(36)"`
	OrderCode string `json:"order_code"      gorm:"type:varchar(24);uniqueIndex"`
	ScopeType string `json:"scope_type"      gorm:"type:varchar(16)"`
	ScopeID   string `json:"scope_id"        gorm:"type:varchar(64)"`
	PlanID    string `json:"plan_id"         gorm:"type:varchar(36)"`
	PlanName  string `json:"plan_name"       gorm:"type:varchar(128)"`
	Mode      string `json:"mode"            gorm:"type:varchar(16);default:'pool'"`
	Seats     int    `json:"seats"`
	Months    int    `json:"months"`
	// BillingTerm is month|quarter|year: the term price the plan line was
	// charged at (UsagePlan.PriceForMonths); empty on add-on orders.
	BillingTerm  string  `json:"billing_term"    gorm:"type:varchar(16)"`
	UnitPriceVND int64   `json:"unit_price_vnd"`
	SubtotalVND  int64   `json:"subtotal_vnd"`
	PromoCodeID  *string `json:"promo_code_id"   gorm:"type:varchar(36)"`
	PromoCode    string  `json:"promo_code"      gorm:"type:varchar(32)"`
	DiscountVND  int64   `json:"discount_vnd"`
	TotalVND     int64   `json:"total_vnd"`
	// RewardVND: the buyer's referral reward balance the order used, taken
	// off after the plan-change credit and the promo code (TotalVND is what
	// is left to transfer). Held by a "spend" ledger row while the order is
	// pending or paid, released when it is cancelled or expires.
	RewardVND      int64      `json:"reward_vnd"`
	Status         string     `json:"status"          gorm:"type:varchar(16);default:'pending'"`
	PaymentMethod  string     `json:"payment_method"  gorm:"type:varchar(32);default:'bank_transfer'"`
	CreatedBy      string     `json:"created_by"      gorm:"type:varchar(36)"`
	ConfirmedBy    string     `json:"confirmed_by"    gorm:"type:varchar(36)"`
	PaidAt         *time.Time `json:"paid_at"`
	ExpiresAt      *time.Time `json:"expires_at"`
	SubscriptionID *string    `json:"subscription_id" gorm:"type:varchar(36)"`
	Note           string     `json:"note"            gorm:"type:text"`
	// Kind is "plan" (a plan, with optional add-ons), "addon" (add-ons
	// bought on the current subscription TargetSubscriptionID) or "seats"
	// (Seats more seats on it for the rest of its period; TargetEndsAt is
	// the end it was priced to: confirming refuses another end).
	Kind                 string     `json:"kind"                   gorm:"type:varchar(16);default:'plan'"`
	TargetSubscriptionID *string    `json:"target_subscription_id" gorm:"type:varchar(36)"`
	TargetEndsAt         *time.Time `json:"target_ends_at,omitempty"`
	// Addons are the add-on lines, prices frozen when the order was made.
	Addons UsageOrderAddonLines `json:"addons"   gorm:"type:jsonb"`
	// CreditVND is taken off a plan change for the unused paid days of the
	// replaced subscription (CreditLines, usage_plan_change.go); it is
	// capped at the subtotal. ReplacesSubscriptionID/ReplacesEndsAt are the
	// subscription it was priced against: confirming refuses another one.
	CreditVND              int64            `json:"credit_vnd"`
	CreditLines            UsageCreditLines `json:"credit_lines"             gorm:"type:jsonb"`
	ReplacesSubscriptionID *string          `json:"replaces_subscription_id" gorm:"type:varchar(36)"`
	ReplacesEndsAt         *time.Time       `json:"replaces_ends_at"`
	// The quote's breakdown, kept so the order page adds up: ProrationVND
	// (in SubtotalVND) pays the seats added for the ProratedDays left on the
	// current period; SavingsVND is what the quarter/year term saved
	// (informational, already in the plan line).
	ProrationVND int64 `json:"proration_vnd"`
	ProratedDays int   `json:"prorated_days"`
	SavingsVND   int64 `json:"savings_vnd"`
	// PricedSeats: the seats of the current seat subscription a plan order
	// (renewal or plan change) was priced against; confirming refuses
	// another count (a seat order added seats meanwhile). nil = not priced
	// against seats (and legacy orders).
	PricedSeats *int `json:"priced_seats,omitempty"`
	// PeriodStartsAt/ResultEndsAt are set when the order is confirmed: the
	// time it bought (a fresh plan: [confirm, end); a renewal: [old end,
	// new end); a seat order: [confirm, package end); an add-on order: the
	// latest end its rights got). The plan-change credit values each order
	// by the share of this period still unused; the receipt shows
	// ResultEndsAt as what the order bought. nil on older orders.
	PeriodStartsAt *time.Time `json:"period_starts_at,omitempty"`
	ResultEndsAt   *time.Time `json:"result_ends_at,omitempty"`
	// RefundID/RefundedAt: a SuperAdmin approved a refund that took back
	// what the order bought (usage_refund.go; migration 000211). The order
	// stays "paid" (the money came in), but it no longer counts as paid
	// time: plan-change credit, the last paid plan order and the refund
	// checks skip it.
	RefundID   *string    `json:"refund_id,omitempty"   gorm:"type:varchar(36)"`
	RefundedAt *time.Time `json:"refunded_at,omitempty"`
	// VAT invoice the buyer asked for (usage_billing_invoice.go): details
	// editable until InvoiceIssuedAt is set by a SuperAdmin.
	UsageOrderInvoice
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TableName returns the table name.
func (UsageOrder) TableName() string { return "usage_orders" }

// UsageQuoteRequest is what the buyer asks for (quote and order share it).
type UsageQuoteRequest struct {
	ScopeType string `json:"scope_type"`
	PlanID    string `json:"plan_id"`
	Months    int    `json:"months"`
	Seats     int    `json:"seats"`
	PromoCode string `json:"promo_code"`
	Note      string `json:"note"`
	// Kind "plan" (default), "addon": add-ons on the scope's current
	// subscription, priced for the rest of its period (PlanID, Months and
	// Seats are then taken from the subscription), or "seats": Seats more
	// seats on the current seat subscription for the rest of its period
	// (PlanID and Months are ignored).
	Kind string `json:"kind"`
	// AddonAgentIDs are the specialist agents bought with it.
	AddonAgentIDs []string `json:"addon_agent_ids"`
	// KeepAddonAgentIDs: on a plan change, the held add-ons to carry over.
	// nil = the default (those that cost nothing to carry).
	KeepAddonAgentIDs *[]string `json:"keep_addon_agent_ids"`
	// ConfirmDuplicate: the buyer saw that the scope already has a plan
	// order waiting for payment and wants another one anyway (without it
	// the order is refused with reason plan_order_pending).
	ConfirmDuplicate bool `json:"confirm_duplicate"`
	// Invoice: the buyer wants a VAT invoice with these details (nil = no
	// invoice; it can still be asked for later on the order).
	Invoice *UsageInvoiceDetails `json:"invoice"`
	// UseReward: pay part of the order with the caller's referral reward
	// balance (up to referral.spend_max_percent of what is left to pay).
	UseReward bool `json:"use_reward"`
	// CallerUserID is the signed-in person asking (the quote shows their
	// reward balance; an order spends it). Set by the handler / CreateOrder,
	// never read from the body.
	CallerUserID string `json:"-"`
}

// UsageQuote prices a request. PromoError is set (and no discount applied)
// when the code was given but cannot be used, so the page can say why
// without failing the whole quote.
type UsageQuote struct {
	Plan         *UsagePlan `json:"plan"`
	Mode         string     `json:"mode"`
	Months       int        `json:"months"`
	Seats        int        `json:"seats"`
	UnitPriceVND int64      `json:"unit_price_vnd"`
	// BillingTerm is the term the plan line is priced by (month|quarter|
	// year); SavingsVND what that saves against paying month by month
	// (0 when the plan has no monthly price or the term is month).
	BillingTerm string `json:"billing_term,omitempty"`
	SavingsVND  int64  `json:"savings_vnd,omitempty"`
	// CurrentSeats is the seat count of the subscription this order renews
	// (0 when it starts a new one). Added seats also pay ProrationVND: the
	// added seats for the ProratedDays left on the current period.
	CurrentSeats int    `json:"current_seats,omitempty"`
	ProratedDays int    `json:"prorated_days,omitempty"`
	ProrationVND int64  `json:"proration_vnd,omitempty"`
	SubtotalVND  int64  `json:"subtotal_vnd"`
	PromoCode    string `json:"promo_code"`
	PromoName    string `json:"promo_name"`
	PromoError   string `json:"promo_error"`
	DiscountVND  int64  `json:"discount_vnd"`
	TotalVND     int64  `json:"total_vnd"`
	// Referral reward balance: RewardVND is what this quote takes off
	// (use_reward), RewardBalanceVND the caller's spendable balance (always
	// filled, 0 when none), RewardMaxVND the most this order may take
	// (min(balance, referral.spend_max_percent of what is left to pay)).
	RewardVND        int64 `json:"reward_vnd"`
	RewardBalanceVND int64 `json:"reward_balance_vnd"`
	RewardMaxVND     int64 `json:"reward_max_vnd"`
	// Kind, TargetSubscriptionID: see UsageQuoteRequest/UsageOrder.
	Kind                 string `json:"kind"`
	TargetSubscriptionID string `json:"target_subscription_id,omitempty"`
	// Addons are the add-on lines; AddonsVND their sum (in SubtotalVND).
	Addons    UsageOrderAddonLines `json:"addons"`
	AddonsVND int64                `json:"addons_vnd"`
	// Plan change: what the order replaces, the credit for its unused paid
	// days (CreditVND applied, CreditUnusedVND the part above the subtotal
	// that is lost), and the choice for each held add-on.
	Replaces        *UsageReplacedSubscription `json:"replaces,omitempty"`
	CreditLines     UsageCreditLines           `json:"credit_lines,omitempty"`
	CreditVND       int64                      `json:"credit_vnd,omitempty"`
	CreditUnusedVND int64                      `json:"credit_unused_vnd,omitempty"`
	HeldAddons      []UsageHeldAddonChoice     `json:"held_addons,omitempty"`
	// SeatsCarried: seats already assigned on the scope's seat subscription
	// that the new one keeps.
	SeatsCarried int `json:"seats_carried,omitempty"`
	// SeatsHeld: seats assigned on that subscription (more than SeatsCarried:
	// the latest assigned are not carried).
	SeatsHeld int `json:"seats_held,omitempty"`
	// SubscriptionEndsAt: when the package ends once this order is applied
	// now (renewal: from the current end).
	SubscriptionEndsAt *time.Time `json:"subscription_ends_at,omitempty"`
	// PricedSeats: see UsageOrder.PricedSeats.
	PricedSeats *int `json:"priced_seats,omitempty"`
}

// DefaultBillingOrderTTLMinutes is how long a pending order waits for its
// transfer unless a SuperAdmin sets billing.order_ttl_minutes.
const DefaultBillingOrderTTLMinutes = 30

// UsageBillingInfo is what the payment page needs besides the order.
type UsageBillingInfo struct {
	// Enabled: a receiving account is configured, so orders can be paid.
	Enabled         bool   `json:"enabled"`
	BankBIN         string `json:"bank_bin"`
	BankName        string `json:"bank_name"`
	BankAccountNo   string `json:"bank_account_no"`
	BankAccountName string `json:"bank_account_name"`
	OrderTTLMinutes int64  `json:"order_ttl_minutes"`
	Contact         string `json:"contact"`
	// The seller printed on receipts (empty = left out).
	SellerName    string `json:"seller_name"`
	SellerTaxCode string `json:"seller_tax_code"`
	SellerAddress string `json:"seller_address"`
}

// UsageOrderFilter narrows an order listing.
type UsageOrderFilter struct {
	ScopeType string
	ScopeID   string
	Status    string
	CreatedBy string
	// Kind: plan|addon|seats ("" = all).
	Kind string
	// AwaitingAdmin keeps the orders only a SuperAdmin can move on (the
	// badge count of CountOrdersAwaitingAdmin).
	AwaitingAdmin bool
	// InvoiceRequested: only orders that asked for a VAT invoice.
	InvoiceRequested bool
	Limit            int
}

// UsageOrderView is an order as pages show it: with the name of what it
// buys for and the ready-made VietQR image URL when billing is enabled.
type UsageOrderView struct {
	*UsageOrder
	ScopeName string `json:"scope_name"`
	// TransferContent is what the buyer must write in the transfer so the
	// payment can be matched to the order.
	TransferContent string `json:"transfer_content"`
	QRURL           string `json:"qr_url"`
	// The single-order view (GetOrder/GetOrderByCode) adds:
	// SubscriptionEndsAt, the end a paid order bought (ResultEndsAt; older
	// orders: the end of the package it went into, while that subscription
	// is active); ReceivedVND, what short
	// transfers for a pending order have brought so far (the QR then asks
	// for the rest); LastPayment, the latest transfer matched to the order.
	SubscriptionEndsAt *time.Time         `json:"subscription_ends_at,omitempty"`
	ReceivedVND        int64              `json:"received_vnd,omitempty"`
	LastPayment        *UsageOrderPayment `json:"last_payment,omitempty"`
	// AdminInvoiceIssuedBy: who marked the VAT invoice issued; set by the
	// SuperAdmin routes only (WithAdminFields), never shown to buyers.
	AdminInvoiceIssuedBy string `json:"invoice_issued_by,omitempty"`
}

// WithAdminFields adds what only a SuperAdmin sees to the view.
func (v *UsageOrderView) WithAdminFields() *UsageOrderView {
	if v != nil && v.UsageOrder != nil {
		v.AdminInvoiceIssuedBy = v.InvoiceIssuedBy
	}
	return v
}

// UsageOrderPayment is a transfer as the buyer sees it on the order page.
type UsageOrderPayment struct {
	AmountVND    int64     `json:"amount_vnd"`
	Status       string    `json:"status"`
	TransactedAt time.Time `json:"transacted_at"`
}

// Incoming payments.
//
// A payment checker (a bank-statement poller, a SePay/Casso-style
// service) pushes each incoming transfer to POST /billing/payments/webhook
// with the shared secret of BillingWebhookSecretSettingKey. The transfer is
// stored once per (source, external_id); one whose content carries the
// code of a pending order and covers its total confirms that order.
// Everything else is kept with a status for SuperAdmin to settle by hand.

const (
	// BillingWebhookSecretSettingKey holds the secret the checker sends
	// (a system setting SuperAdmin sets on the billing page, read on every
	// request); BillingWebhookSecretEnv is its fallback while no value is
	// saved. The webhook is off (503) while both are empty.
	BillingWebhookSecretSettingKey = "billing.webhook_secret"
	BillingWebhookSecretEnv        = "BILLING_WEBHOOK_SECRET"

	// UsagePaymentMatched: the transfer confirmed its order.
	UsagePaymentMatched = "matched"
	// UsagePaymentUnmatched: no known order code in the content.
	UsagePaymentUnmatched = "unmatched"
	// UsagePaymentUnderpaid: the order is pending but the amount is short.
	UsagePaymentUnderpaid = "underpaid"
	// UsagePaymentOrderClosed: the order was already paid or cancelled,
	// or had expired before the transfer was made.
	UsagePaymentOrderClosed = "order_closed"
	// UsagePaymentConfirmFailed: the order matched but applying it failed
	// (e.g. the subscription has grown more seats than the order pays).
	UsagePaymentConfirmFailed = "confirm_failed"
	// UsagePaymentIgnored: not money in to the receiving account.
	UsagePaymentIgnored = "ignored"

	UsagePaymentDirectionIn  = "in"
	UsagePaymentDirectionOut = "out"
)

// UsagePaymentHeldStatuses are the transfers that brought money for an
// order without paying it: short, refused at confirmation, or arrived
// while the order was closed. A pending order holding any of them cannot
// be cancelled by its buyer, and SuperAdmin is asked to look at it.
var UsagePaymentHeldStatuses = []string{
	UsagePaymentUnderpaid, UsagePaymentConfirmFailed, UsagePaymentOrderClosed,
}

// UsagePaymentWebhookRequest is one transaction as the checker reports it.
type UsagePaymentWebhookRequest struct {
	// Source names the checker ("sepay", "casso", "bank-poller"); with
	// TransactionID it identifies the transaction, so a resend is a no-op.
	Source        string `json:"source"`
	TransactionID string `json:"transaction_id"`
	// AmountVND is the transferred amount in đồng.
	AmountVND int64 `json:"amount_vnd"`
	// Content is the transfer description; the order code is found in it.
	Content string `json:"content"`
	// AccountNo is the receiving account; when given it must be the
	// configured one.
	AccountNo string `json:"account_no"`
	// Direction is "in" (default) or "out"; outgoing money is ignored.
	Direction string `json:"direction"`
	// TransactedAt is when the bank booked the transfer (default: now).
	TransactedAt *time.Time `json:"transacted_at"`
}

// UsagePaymentTransaction is one row of usage_payment_transactions.
type UsagePaymentTransaction struct {
	ID           string    `json:"id"            gorm:"primaryKey;type:varchar(36)"`
	Source       string    `json:"source"        gorm:"type:varchar(32)"`
	ExternalID   string    `json:"external_id"   gorm:"type:varchar(128)"`
	AmountVND    int64     `json:"amount_vnd"`
	Content      string    `json:"content"       gorm:"type:text"`
	AccountNo    string    `json:"account_no"    gorm:"type:varchar(64)"`
	TransactedAt time.Time `json:"transacted_at"`
	Status       string    `json:"status"        gorm:"type:varchar(24)"`
	// Reason says why a transaction did not confirm its order.
	Reason    string    `json:"reason"        gorm:"type:text"`
	OrderID   *string   `json:"order_id"      gorm:"type:varchar(36)"`
	OrderCode string    `json:"order_code"    gorm:"type:varchar(24)"`
	Raw       JSON      `json:"raw"           gorm:"type:jsonb"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TableName returns the table name.
func (UsagePaymentTransaction) TableName() string { return "usage_payment_transactions" }

// UsagePaymentFilter narrows and pages a transaction listing (newest
// first).
type UsagePaymentFilter struct {
	Status string
	Offset int
	Limit  int
}

// UsagePaymentResult answers the webhook: the stored transaction, the
// order it confirmed (or matched), and whether it had been received before.
type UsagePaymentResult struct {
	Transaction *UsagePaymentTransaction `json:"transaction"`
	Order       *UsageOrderView          `json:"order,omitempty"`
	Duplicate   bool                     `json:"duplicate"`
}
