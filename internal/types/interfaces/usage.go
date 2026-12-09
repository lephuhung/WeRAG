package interfaces

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

// UsageCounterRepository persists the usage_counters table.
type UsageCounterRepository interface {
	// Add applies every increment atomically (insert-or-add). Increments
	// with the same key are merged before the write.
	Add(ctx context.Context, increments []types.UsageIncrement) error
	// Get returns the rows of one scope for the given period keys.
	Get(ctx context.Context, scopeType, scopeID string, periodKeys []string) ([]*types.UsageCounter, error)
	// GetMany is Get for several scopes of one type in one read.
	GetMany(ctx context.Context, scopeType string, scopeIDs, periodKeys []string) ([]*types.UsageCounter, error)
	// SumByPeriod sums every scope of scopeType for one period, per metric.
	SumByPeriod(ctx context.Context, scopeType, periodKey string) ([]*types.UsageCounter, error)
	// SumDays sums the day rows (YYYY-MM-DD) of one scope from fromDay to
	// toDay inclusive, per metric; the quota cycles read it.
	SumDays(ctx context.Context, scopeType, scopeID string, metrics []string, fromDay, toDay string) (map[string]int64, error)
	// DeleteScope removes every counter row of one scope. Only lifetime
	// scopes are reset this way (a session whose messages were cleared);
	// organization and person rows are history and never deleted.
	DeleteScope(ctx context.Context, scopeType, scopeID string) error
	// AddMessageUsage marks messageID's token usage as counted and applies
	// increments in one transaction, reporting whether this call counted
	// it. A message saved several times is thereby counted once, and a
	// failed add leaves it to be counted by the next save.
	AddMessageUsage(ctx context.Context, messageID string, increments []types.UsageIncrement) (bool, error)
}

// UsageMemberReportRepository reads what the member usage report needs.
// The usage counter repository implements it; it is kept apart from
// UsageCounterRepository so the meter and the guard never depend on it.
type UsageMemberReportRepository interface {
	// ListMemberCounters returns every "member" counter row of tenantID
	// (types.UsageScopeMember) for one month key.
	ListMemberCounters(ctx context.Context, tenantID uint64, monthKey string) ([]*types.UsageCounter, error)
	// FirstMemberDay is the earliest Vietnam day (YYYY-MM-DD) of monthKey
	// with a "member" day row of tenantID, "" when there is none.
	FirstMemberDay(ctx context.Context, tenantID uint64, monthKey string) (string, error)
	// SumMessageUsageByUser sums the chat history of tenantID's sessions
	// (deleted ones included: the usage was spent) in [from, to) per
	// session owner: questions = user messages, tokens from the assistant
	// messages' usage. No OCR and no cost (neither is kept on messages).
	SumMessageUsageByUser(ctx context.Context, tenantID uint64, from, to time.Time) (map[string]types.UsagePeriodTotals, error)
}

// UsageMeter records usage as it happens and answers usage queries.
// Recording is best-effort: a metering failure is logged and never fails
// the chat turn that triggered it.
type UsageMeter interface {
	// RecordQuestion counts one question for the organization, for the person
	// when userID is a real one, and for the session when sessionID is set.
	RecordQuestion(ctx context.Context, tenantID uint64, userID, sessionID string)
	// RecordMessageUsage folds an assistant message's token usage into the
	// counters, once per message. Nil usage or non-assistant rows are ignored.
	RecordMessageUsage(ctx context.Context, msg *types.Message)
	// RecordOCRUsage counts the vision/OCR model calls that read a chat
	// attachment: pages images or scanned pages, usage their summed token
	// usage. The tokens join the token quota (metric "tokens") and are
	// also kept apart as "ocr_tokens"/"ocr_pages".
	RecordOCRUsage(ctx context.Context, tenantID uint64, userID, sessionID string, pages int, usage types.VLMUsage)
	// RecordMCPUsage counts one charged personal MCP call: chargedTokens
	// (dataTokens x mcp.token_multiplier) join the token quota ("tokens")
	// and "mcp_charged_tokens"; dataTokens go to "mcp_data_tokens", and
	// "mcp_calls" grows by one (also for an empty result). Same scopes as RecordOCRUsage, no session.
	RecordMCPUsage(ctx context.Context, tenantID uint64, userID string, dataTokens, chargedTokens int64)
	// ResetSession zeroes a session's lifetime counters, after its messages
	// were cleared: the per-session caps then count from the new start.
	ResetSession(ctx context.Context, sessionID string)
	// Summary returns today's and this month's counters for the person and
	// the organization.
	Summary(ctx context.Context, tenantID uint64, userID string) (*types.UsageSummary, error)
	// PlatformTotals sums every organization for today and this month.
	PlatformTotals(ctx context.Context) (*types.UsageStats, error)
}

// UsagePlanRepository persists usage_plans, usage_subscriptions and
// usage_seats.
type UsagePlanRepository interface {
	ListPlans(ctx context.Context, includeInactive bool) ([]*types.UsagePlan, error)
	GetPlan(ctx context.Context, id string) (*types.UsagePlan, error)
	CreatePlan(ctx context.Context, plan *types.UsagePlan) error
	UpdatePlan(ctx context.Context, plan *types.UsagePlan) error
	DeletePlan(ctx context.Context, id string) error
	CountSubscriptionsByPlan(ctx context.Context, planID string) (int64, error)

	ListSubscriptions(ctx context.Context, filter types.UsageSubscriptionFilter) ([]*types.UsageSubscription, error)
	GetSubscription(ctx context.Context, id string) (*types.UsageSubscription, error)
	// GetActiveSubscription returns the active subscription of one scope
	// with its plan loaded, or nil when there is none.
	GetActiveSubscription(ctx context.Context, scopeType, scopeID string) (*types.UsageSubscription, error)
	// ListActiveSubscriptions is GetActiveSubscription for many scopes of
	// one type in one read (with the plan), keyed by scope id.
	ListActiveSubscriptions(ctx context.Context, scopeType string, scopeIDs []string) (map[string]*types.UsageSubscription, error)
	CreateSubscription(ctx context.Context, sub *types.UsageSubscription) error
	UpdateSubscription(ctx context.Context, sub *types.UsageSubscription) error
	DeleteSubscription(ctx context.Context, id string) error

	ListSeats(ctx context.Context, subscriptionID string) ([]*types.UsageSeat, error)
	CountSeats(ctx context.Context, subscriptionID string) (int64, error)
	HasSeat(ctx context.Context, subscriptionID, userID string) (bool, error)
	AddSeat(ctx context.Context, seat *types.UsageSeat) error
	RemoveSeat(ctx context.Context, subscriptionID, userID string) error

	// ListSubscriptionAddons lists the add-on agents of a subscription,
	// with the agent names filled.
	ListSubscriptionAddons(ctx context.Context, subscriptionID string) ([]*types.UsageSubscriptionAddon, error)
	// UpsertSubscriptionAddon inserts the (subscription, agent) row or
	// updates it without ever shortening it (types.MergeSubscriptionAddon).
	UpsertSubscriptionAddon(ctx context.Context, addon *types.UsageSubscriptionAddon) error
	// PinSubscriptionAddonEnd gives a right with no end the end `end`.
	PinSubscriptionAddonEnd(ctx context.Context, subscriptionID, agentID string, end time.Time) error
	// ProfileBuiltinAgents returns the stored rows of built-in agents in the
	// configuration profile(s), for the plans' included agents.
	ProfileBuiltinAgents(ctx context.Context, ids []string) ([]*types.CustomAgent, error)
	// PendingOrderAddons returns, per pending order of a scope, the add-on
	// agent ids it buys (to refuse a second order for the same add-on).
	PendingOrderAddons(ctx context.Context, scopeType, scopeID string) (map[string][]string, error)
	// DeleteSubscriptionAddon removes the row; false when there was none.
	DeleteSubscriptionAddon(ctx context.Context, subscriptionID, agentID string) (bool, error)
	// CustomAgentDistribution returns the distribution of a live custom
	// (not built-in) agent; found is false when no such agent exists.
	CustomAgentDistribution(ctx context.Context, agentID string) (distribution string, found bool, err error)
	// LiveAddonAgents lists the live, switched-on custom agents of
	// distribution "addon" (id + name, one per id, by name): what a plan
	// may include, and the names of the agents plans include.
	LiveAddonAgents(ctx context.Context) ([]types.UsagePlanAgent, error)

	// Catalogue of specialist agents sold with plans (usage_agent_addons).
	// Listings fill the agent name, availability and holder count.
	ListAgentAddons(ctx context.Context, includeInactive bool) ([]*types.UsageAgentAddon, error)
	GetAgentAddon(ctx context.Context, agentID string) (*types.UsageAgentAddon, error)
	CreateAgentAddon(ctx context.Context, row *types.UsageAgentAddon) error
	UpdateAgentAddon(ctx context.Context, row *types.UsageAgentAddon) error
	DeleteAgentAddon(ctx context.Context, agentID string) (bool, error)
	AgentAddonCatalogueSync
}

// AgentAddonCatalogueSync keeps the add-on catalogue in step with the
// agents: the custom agent service calls it after an agent is updated or
// deleted.
type AgentAddonCatalogueSync interface {
	// DeactivateUnsellableAgentAddon switches the catalogue row of agentID
	// off unless a live custom agent with that id is still an addon agent.
	DeactivateUnsellableAgentAddon(ctx context.Context, agentID string) error
}

// UsageGuard decides whether a chat turn may start.
type UsageGuard interface {
	// CheckTurn returns the grant a turn runs under (the plan's per-turn
	// caps), or a 429 *errors.AppError whose details are a
	// types.UsageDenial. While usage.enforce is off, and for SystemAdmins,
	// it grants without caps. A storage failure is logged and lets the turn
	// through uncapped: a broken meter must not take chat down.
	//
	// sessionID ("" = none) is checked against the plan's per-session caps:
	// with SessionCapHard a used-up session is refused with reason
	// session_limit; with SessionCapSoft the turn goes through and the
	// grant's Session says the cap is reached. Either way the grant's
	// Session carries the 80% warning.
	CheckTurn(
		ctx context.Context, tenantID uint64, userID, sessionID string, capMode types.SessionCapMode,
	) (*types.UsageTurnGrant, error)
	// Entitlement resolves the subscription governing the caller with its
	// current consumption; nil when there is none.
	Entitlement(ctx context.Context, tenantID uint64, userID string) (*types.UsageEntitlement, error)
	// Enforced reports the usage.enforce setting.
	Enforced(ctx context.Context) bool
	// CheckMCPCall decides whether a personal MCP call (/mcp with a
	// personal token) may run, and with which mcp.token_multiplier. With
	// usage.enforce off it allows. Otherwise it refuses, with the same 429
	// a chat turn gets, a caller without a current package, without a
	// seat, or with a limit used up, and, with reason mcp_daily_limit, a
	// person whose charged MCP tokens today reached the plan's optional
	// mcp.daily_tokens (unset or 0 = no daily cap). MCP needs no plan
	// switch: every package includes it. It reserves no question. A
	// storage failure is logged and lets the call through.
	CheckMCPCall(ctx context.Context, tenantID uint64, userID string) (*types.UsageMCPGrant, error)
	// MCPTokenMultiplier is mcp.token_multiplier clamped to its range: what
	// CheckMCPCall grants, for display.
	MCPTokenMultiplier(ctx context.Context) int64
	// PreviewSession resolves the plan CheckTurn would apply to a turn of
	// sessionID, and the session's lifetime counters, without counting,
	// refusing or creating anything (read-only; for display). capMode only
	// sets the preview's Session.Soft.
	PreviewSession(
		ctx context.Context, tenantID uint64, userID, sessionID string, capMode types.SessionCapMode,
	) (*types.UsageSessionPreview, error)
}

// UsagePlanService is the SuperAdmin management surface for packages.
type UsagePlanService interface {
	ListPlans(ctx context.Context, includeInactive bool) ([]*types.UsagePlan, error)
	GetPlan(ctx context.Context, id string) (*types.UsagePlan, error)
	CreatePlan(ctx context.Context, plan *types.UsagePlan) (*types.UsagePlan, error)
	UpdatePlan(ctx context.Context, plan *types.UsagePlan) (*types.UsagePlan, error)
	// DeletePlan removes a plan nobody subscribes to; otherwise it fails
	// and the caller should deactivate the plan instead.
	DeletePlan(ctx context.Context, id string) error
	// GrantSignupPlan gives a new account the personal plan of the setting
	// usage.signup_plan_id (nil, nil when none is set or applies).
	GrantSignupPlan(ctx context.Context, userID string) (*types.UsageSubscriptionView, error)

	ListSubscriptions(ctx context.Context, filter types.UsageSubscriptionFilter) ([]*types.UsageSubscriptionView, error)
	GetSubscription(ctx context.Context, id string) (*types.UsageSubscriptionView, error)
	// CreateSubscription attaches a plan to a scope. An existing active
	// subscription of that scope is cancelled first (plan change).
	CreateSubscription(ctx context.Context, sub *types.UsageSubscription) (*types.UsageSubscriptionView, error)
	UpdateSubscription(ctx context.Context, sub *types.UsageSubscription) (*types.UsageSubscriptionView, error)
	DeleteSubscription(ctx context.Context, id string) error
	// TenantOverview lists every organization with its subscription and usage.
	TenantOverview(ctx context.Context) ([]*types.UsageTenantOverview, error)

	ListSeats(ctx context.Context, subscriptionID string) ([]*types.UsageSeat, error)
	AssignSeat(ctx context.Context, subscriptionID, userID, assignedBy string) error
	RevokeSeat(ctx context.Context, subscriptionID, userID string) error

	// ListSubscriptionAddons, GrantSubscriptionAddon and
	// RevokeSubscriptionAddon manage the specialist ("addon") agents a
	// subscription may use (usage_subscription_addons). Phase A: SuperAdmin
	// grants by hand (tests, negotiated deals); purchases come in phase C.
	ListSubscriptionAddons(ctx context.Context, subscriptionID string) ([]*types.UsageSubscriptionAddon, error)
	GrantSubscriptionAddon(ctx context.Context, subscriptionID string, grant types.UsageSubscriptionAddonGrant, grantedBy string) (*types.UsageSubscriptionAddon, error)
	RevokeSubscriptionAddon(ctx context.Context, subscriptionID, agentID string) error

	// Catalogue of specialist agents sold with plans (SuperAdmin). Only an
	// addon agent may be listed; price >= 0; plan ids must exist.
	ListAgentAddons(ctx context.Context, includeInactive bool) (*types.UsageAgentAddonCatalogue, error)
	CreateAgentAddon(ctx context.Context, row *types.UsageAgentAddon) (*types.UsageAgentAddon, error)
	UpdateAgentAddon(ctx context.Context, row *types.UsageAgentAddon) (*types.UsageAgentAddon, error)
	DeleteAgentAddon(ctx context.Context, agentID string) error

	// TenantUsage is the organization-facing view: its active subscription
	// with consumption and its seats. Enforced mirrors usage.enforce.
	TenantUsage(ctx context.Context, tenantID uint64) (*types.UsageTenantUsage, error)
	// AssignTenantSeat gives an active member of the organization a seat of
	// the organization's seat-mode subscription (Tenant Admin action).
	AssignTenantSeat(ctx context.Context, tenantID uint64, userID, assignedBy string) error
	// RevokeTenantSeat takes a seat of the organization's subscription back.
	RevokeTenantSeat(ctx context.Context, tenantID uint64, userID string) error
	// TenantMemberUsage is the member usage report of one organization for
	// one month ("YYYY-MM", "" = this month, Vietnam calendar). withCost
	// operator is an explicit human SuperAdmin: they see the operator's cost
	// and, by name, the people with usage who are not members.
	TenantMemberUsage(ctx context.Context, tenantID uint64, month string, operator bool) (*types.UsageMemberReport, error)
}

// UsageBillingRepository stores promo codes and orders.
type UsageBillingRepository interface {
	ListPromos(ctx context.Context, includeInactive bool) ([]*types.UsagePromoCode, error)
	GetPromo(ctx context.Context, id string) (*types.UsagePromoCode, error)
	// GetPromoByCode returns nil, nil when no such code exists.
	GetPromoByCode(ctx context.Context, code string) (*types.UsagePromoCode, error)
	CreatePromo(ctx context.Context, promo *types.UsagePromoCode) error
	UpdatePromo(ctx context.Context, promo *types.UsagePromoCode) error
	DeletePromo(ctx context.Context, id string) error
	// AddPromoUse changes used_count by delta (-1 when an order is
	// cancelled or expires).
	AddPromoUse(ctx context.Context, id string, delta int) error
	// ReservePromoUse takes one use atomically and reports false when the
	// code has none left (max_uses reached).
	ReservePromoUse(ctx context.Context, id string) (bool, error)

	CreateOrder(ctx context.Context, order *types.UsageOrder) error
	GetOrder(ctx context.Context, id string) (*types.UsageOrder, error)
	// GetOrderForUpdate reads an order and locks it for the transaction.
	GetOrderForUpdate(ctx context.Context, id string) (*types.UsageOrder, error)
	GetOrderByCode(ctx context.Context, code string) (*types.UsageOrder, error)
	ListOrders(ctx context.Context, filter types.UsageOrderFilter) ([]*types.UsageOrder, error)
	// CountOrdersAwaitingAdmin counts the orders only a SuperAdmin can move
	// on: pending at 0 đồng, or pending/expired holding money
	// (UsagePaymentHeldStatuses); UsageOrderFilter.AwaitingAdmin lists them.
	CountOrdersAwaitingAdmin(ctx context.Context) (int64, error)
	// CountInvoicesToIssue counts the paid orders asking for a VAT invoice
	// that no SuperAdmin has marked issued yet.
	CountInvoicesToIssue(ctx context.Context) (int64, error)
	// ReceivedByOrder is, per order, the largest per-source sum of the
	// transfers in UsagePaymentHeldStatuses (one query; two checkers'
	// reports of the same money do not add up).
	ReceivedByOrder(ctx context.Context, orderIDs []string) (map[string]int64, error)
	UpdateOrder(ctx context.Context, order *types.UsageOrder) error
	// ExpirePendingOrders flips pending orders past their expires_at and
	// returns the ones this call flipped so promo uses can be released.
	// Orders of 0 đồng never expire: they wait for a SuperAdmin.
	ExpirePendingOrders(ctx context.Context, now time.Time) ([]*types.UsageOrder, error)
	// InTransaction runs fn in one transaction; the usage plan repository
	// called with fn's ctx writes in it too.
	InTransaction(ctx context.Context, fn func(ctx context.Context) error) error
	// LockScope serialises order settlement for one scope until the
	// transaction of ctx ends.
	LockScope(ctx context.Context, scopeType, scopeID string) error

	// CreatePaymentTransaction inserts t unless (source, external_id) is
	// already stored, and reports whether it inserted. In a transaction a
	// concurrent insert of the same key waits for the other to commit.
	CreatePaymentTransaction(ctx context.Context, t *types.UsagePaymentTransaction) (bool, error)
	GetPaymentTransactionByExternalID(ctx context.Context, source, externalID string) (*types.UsagePaymentTransaction, error)
	UpdatePaymentTransaction(ctx context.Context, t *types.UsagePaymentTransaction) error
	// ListOrderPayments returns the transfers matched to one order, newest
	// first.
	ListOrderPayments(ctx context.Context, orderID string) ([]*types.UsagePaymentTransaction, error)
	// ListPaymentTransactions returns one page and the total matching filter.
	ListPaymentTransactions(ctx context.Context, filter types.UsagePaymentFilter) ([]*types.UsagePaymentTransaction, int64, error)
}

// UsageBillingService quotes, takes and settles orders for usage packages.
type UsageBillingService interface {
	BillingInfo(ctx context.Context) *types.UsageBillingInfo
	// PurchasablePlans lists active plans of a scope kind that carry a price.
	// Each plan carries the basic agents it includes and the add-ons sold
	// with it.
	PurchasablePlans(ctx context.Context, scopeKind string) ([]*types.UsagePlanOffer, error)
	// SignupGift is the package a new account receives (nil, nil when none
	// is set or the plan cannot be granted — the same rules as
	// UsagePlanService.GrantSignupPlan).
	SignupGift(ctx context.Context) (*types.UsageSignupGift, error)
	// ScopeAddons is a scope's current subscription with the add-ons it
	// holds and those it may still buy on it (kind "addon" orders).
	ScopeAddons(ctx context.Context, scopeType, scopeID string) (*types.UsageScopeAddons, error)
	// Quote prices req for scopeID. Renewing a seat subscription with fewer
	// seats is refused; more seats also pay the added seats for the time
	// left on the current period.
	Quote(ctx context.Context, req types.UsageQuoteRequest, scopeID string) (*types.UsageQuote, error)
	// CreateOrder freezes a quote for scopeID. A promo that cannot be used
	// is an error here (the quote already told the buyer). A plan order
	// while the scope has another plan order waiting for payment is refused
	// (409, reason plan_order_pending) unless req.ConfirmDuplicate. Total 0
	// orders wait for a SuperAdmin and never expire.
	CreateOrder(ctx context.Context, req types.UsageQuoteRequest, scopeID, createdBy string) (*types.UsageOrderView, error)
	// GetOrder and GetOrderByCode return the single-order view (resulting
	// package end, transfers received).
	GetOrder(ctx context.Context, id string) (*types.UsageOrderView, error)
	GetOrderByCode(ctx context.Context, code string) (*types.UsageOrderView, error)
	ListOrders(ctx context.Context, filter types.UsageOrderFilter) ([]*types.UsageOrderView, error)
	// CountOrdersAwaitingAdmin counts the orders only a SuperAdmin can move
	// on: pending at 0 đồng, or pending/expired holding money that did not
	// confirm them.
	CountOrdersAwaitingAdmin(ctx context.Context) (int64, error)
	// AdminCounts are the SuperAdmin billing badges: orders awaiting a
	// SuperAdmin and VAT invoices to issue.
	AdminCounts(ctx context.Context) (*types.UsageBillingAdminCounts, error)
	// LastInvoiceDetails are the VAT invoice details of the scope's latest
	// order that asked for one (nil when none did), to prefill a new order.
	LastInvoiceDetails(ctx context.Context, scopeType, scopeID string) (*types.UsageInvoiceDetails, error)
	// UpdateOrderInvoice asks for, changes or withdraws the VAT invoice of
	// a pending or paid order. Refused once the invoice was marked issued
	// (409, reason invoice_issued) and on cancelled/expired orders (409,
	// reason invoice_order_closed); bad details are a 400 whose reason
	// names the field (types.UsageInvoiceDetails.Normalize).
	UpdateOrderInvoice(ctx context.Context, id string, req types.UsageInvoiceUpdate) (*types.UsageOrderView, error)
	// MarkInvoiceIssued records that the VAT invoice of a paid order was
	// issued in the external system (SuperAdmin; again to correct the
	// number/series/date). Refused (409) unless the order is paid
	// (order_not_paid) and asked for an invoice (invoice_not_requested).
	MarkInvoiceIssued(ctx context.Context, id, by string, req types.UsageInvoiceIssue) (*types.UsageOrderView, error)
	// UnmarkInvoiceIssued undoes MarkInvoiceIssued (a mistake): the buyer
	// may edit the details again.
	UnmarkInvoiceIssued(ctx context.Context, id string) (*types.UsageOrderView, error)
	// OrderReceipt is the receipt of a paid order (409, reason
	// order_not_paid, otherwise). The caller checks access to the order.
	OrderReceipt(ctx context.Context, order *types.UsageOrderView) (*types.UsageOrderReceipt, error)
	// CancelOrder voids a pending order and releases its promo use. An
	// order that has received money is refused (409, reason
	// payment_received) unless force (SuperAdmin).
	CancelOrder(ctx context.Context, id string, force bool) (*types.UsageOrderView, error)
	// ReopenOrder puts an expired order back to pending (SuperAdmin, e.g.
	// money that came after it expired): its promo use is taken again and
	// it gets a fresh payment window; transfers already recorded for it are
	// settled again and confirm it when one source's add up to the total.
	// A plan order is refused (409, plan_order_pending) while the scope has
	// another plan order pending, unless force. Confirming still refuses a
	// plan change whose replaced package has moved.
	ReopenOrder(ctx context.Context, id string, force bool) (*types.UsageOrderView, error)
	// ConfirmOrder marks a pending order paid and applies it: the scope's
	// current subscription of the same plan is extended by the order's
	// months (seats raised to the order's; an order for fewer seats than
	// the subscription now has is refused), otherwise a new subscription
	// replaces whatever the scope had. Settlement is one transaction, so a
	// failed confirmation leaves nothing applied and a retry applies once.
	ConfirmOrder(ctx context.Context, id, confirmedBy string) (*types.UsageOrderView, error)
	// RecordPayment stores a transfer pushed by the payment checker (a
	// resend returns the stored one with Duplicate set) and confirms the
	// order whose code is in its content when the amount covers it.
	RecordPayment(ctx context.Context, req types.UsagePaymentWebhookRequest, raw []byte) (*types.UsagePaymentResult, error)
	// ListPayments returns one page of stored transfers and the total.
	ListPayments(ctx context.Context, filter types.UsagePaymentFilter) ([]*types.UsagePaymentTransaction, int64, error)
	// PaymentWebhookSecret is the secret the checker must send ("" = the
	// webhook is off): the billing.webhook_secret setting, else
	// BILLING_WEBHOOK_SECRET.
	PaymentWebhookSecret(ctx context.Context) string

	ListPromos(ctx context.Context, includeInactive bool) ([]*types.UsagePromoCode, error)
	CreatePromo(ctx context.Context, promo *types.UsagePromoCode) (*types.UsagePromoCode, error)
	UpdatePromo(ctx context.Context, promo *types.UsagePromoCode) (*types.UsagePromoCode, error)
	DeletePromo(ctx context.Context, id string) error
}
