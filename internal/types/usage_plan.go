package types

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Usage packages (phase 2): plans, subscriptions, seats.
//
// A plan is a named bundle of limits that SuperAdmin edits at runtime. A
// subscription attaches a plan to a scope — an organization or a person — for
// a period. Organization subscriptions run in one of two modes: "pool"
// (everyone draws from the organization's counters) or "seat" (the
// organization buys N seats, each seat holder has their own counters and a
// Tenant Admin assigns the seats). Without an active subscription a turn
// is refused once enforcement is switched on.

const (
	UsagePeriodDay   = "day"
	UsagePeriodMonth = "month"

	UsageModePool = "pool"
	UsageModeSeat = "seat"

	UsagePlanScopeTenant = "tenant"
	UsagePlanScopeUser   = "user"

	// UsageSystemAdminPlanCode is the personal, unlimited package every
	// SuperAdmin holds (seeded by migration 000140, editable like any plan).
	// A subscription to it counts only while its holder is a SuperAdmin.
	UsageSystemAdminPlanCode = "system-admin"
	// UsageGuestPlanCode is the personal package of a Guest chatting in the
	// public portal (seeded by migration 000172 with 10 questions a day,
	// editable like any plan). The usage guard subscribes a Guest to it on
	// the first lookup; it counts only in the public portal.
	UsageGuestPlanCode = "guest"
	// UsageGuestPlanID is the fixed id of the guest plan row migration 000172
	// seeds. The usage guard finds the guest plan by this id, never by code,
	// so a plan someone else named "guest" is not taken for it (the row is
	// seeded with code "guest-chat" when "guest" is already in use).
	UsageGuestPlanID = "00000000-0000-4000-8000-000000000172"

	UsageSubscriptionActive    = "active"
	UsageSubscriptionCancelled = "cancelled"

	// UsageEnforceSettingKey is the system_settings switch of the
	// pre-flight check. ON by default (UsageEnforceDefault): the product
	// always enforces packages; turning it off is for testing only.
	UsageEnforceSettingKey = "usage.enforce"
	// UsageEnforceDefault is usage.enforce when no SuperAdmin saved a value.
	UsageEnforceDefault = true

	// MCPTokenMultiplierSettingKey: a personal MCP call is charged its data
	// tokens times this whole number (1 to 10), read per call so a change
	// applies to the next one.
	MCPTokenMultiplierSettingKey = "mcp.token_multiplier"
	// DefaultMCPTokenMultiplier is mcp.token_multiplier when unset.
	DefaultMCPTokenMultiplier = 2
	// MinMCPTokenMultiplier / MaxMCPTokenMultiplier bound the setting.
	MinMCPTokenMultiplier = 1
	MaxMCPTokenMultiplier = 10
)

// UsageMCPGrant is what the guard lets a personal MCP call through with.
type UsageMCPGrant struct {
	// Multiplier is mcp.token_multiplier at the time of the check.
	Multiplier int64
}

// UsageLimit caps one metric over one period. Limit <= 0 means unlimited.
type UsageLimit struct {
	Metric string `json:"metric"`
	Period string `json:"period"`
	Limit  int64  `json:"limit"`
}

// UsageLimits is the JSONB list of limits of a plan or override.
type UsageLimits []UsageLimit

// Scan implements sql.Scanner.
func (l *UsageLimits) Scan(value interface{}) error {
	if value == nil {
		*l = nil
		return nil
	}
	var raw []byte
	switch v := value.(type) {
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return errors.New("usage limits: unsupported scan source")
	}
	if len(raw) == 0 {
		*l = nil
		return nil
	}
	var out []UsageLimit
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	*l = out
	return nil
}

// Value implements driver.Valuer.
func (l UsageLimits) Value() (driver.Value, error) {
	if l == nil {
		return "[]", nil
	}
	b, err := json.Marshal(l)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Validate rejects unknown metrics and periods.
func (l UsageLimits) Validate() error {
	for i, lim := range l {
		switch lim.Metric {
		case UsageMetricQuestions, UsageMetricTokens:
		default:
			return fmt.Errorf("limits[%d]: unknown metric %q", i, lim.Metric)
		}
		switch lim.Period {
		case UsagePeriodDay, UsagePeriodMonth:
		default:
			return fmt.Errorf("limits[%d]: unknown period %q", i, lim.Period)
		}
		if lim.Limit < 0 {
			return fmt.Errorf("limits[%d]: limit must be >= 0", i)
		}
	}
	return nil
}

// UsagePlan is one row of usage_plans.
type UsagePlan struct {
	ID          string      `json:"id"          gorm:"primaryKey;type:varchar(36)"`
	Code        string      `json:"code"        gorm:"type:varchar(64);uniqueIndex"`
	Name        string      `json:"name"        gorm:"type:varchar(128)"`
	Description string      `json:"description" gorm:"type:text"`
	ScopeKind   string      `json:"scope_kind"  gorm:"type:varchar(16);default:'tenant'"`
	Mode        string      `json:"mode"        gorm:"type:varchar(16);default:'pool'"`
	Limits      UsageLimits `json:"limits"      gorm:"type:jsonb"`
	Features    JSON        `json:"features"    gorm:"type:jsonb"`
	PriceLabel  string      `json:"price_label" gorm:"type:varchar(128)"`
	// PriceVND is the list price per month in Vietnamese đồng; in seat
	// mode it is per seat per month. 0 = free / not sold online.
	PriceVND int64 `json:"price_vnd"`
	// PriceQuarterVND and PriceYearVND are the prices of a quarter (3
	// months) and a year (12 months), per seat in seat mode; usually below
	// 3 or 12 monthly prices. 0 = that term is sold at the monthly price
	// (or not at all when PriceVND is 0 too). See PriceForMonths.
	PriceQuarterVND int64 `json:"price_quarter_vnd"`
	PriceYearVND    int64 `json:"price_year_vnd"`
	SortOrder       int   `json:"sort_order"`
	IsActive        bool  `json:"is_active"   gorm:"default:true"`
	// IncludedAgentIDs are specialist ("addon" distribution) agents the plan
	// includes: every current subscriber sees them with no purchase
	// (migration 000191). The basic agents are not listed here.
	IncludedAgentIDs UsageAgentIDList `json:"included_agent_ids" gorm:"type:jsonb"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

// IncludesAgent reports whether the plan includes the addon agent agentID.
func (p *UsagePlan) IncludesAgent(agentID string) bool {
	if p == nil {
		return false
	}
	for _, id := range p.IncludedAgentIDs {
		if id == agentID {
			return true
		}
	}
	return false
}

// TableName returns the table name.
func (UsagePlan) TableName() string { return "usage_plans" }

// Billing terms of an order: what PriceForMonths priced it by.
const (
	UsageTermMonth   = "month"
	UsageTermQuarter = "quarter"
	UsageTermYear    = "year"
)

// SoldOnline reports whether the plan has a price for at least one term.
func (p *UsagePlan) SoldOnline() bool {
	return p != nil && (p.PriceVND > 0 || p.PriceQuarterVND > 0 || p.PriceYearVND > 0)
}

// PriceForMonths prices months of the plan (per seat in seat mode) by the
// longest term that divides them: whole years at the year price, whole
// quarters at the quarter price, otherwise months at the monthly price.
// ok is false when no priced term fits (e.g. 2 months of a plan sold only
// by the year).
func (p *UsagePlan) PriceForMonths(months int) (total int64, term string, ok bool) {
	if p == nil || months <= 0 {
		return 0, "", false
	}
	switch {
	case p.PriceYearVND > 0 && months%12 == 0:
		return p.PriceYearVND * int64(months/12), UsageTermYear, true
	case p.PriceQuarterVND > 0 && months%3 == 0:
		return p.PriceQuarterVND * int64(months/3), UsageTermQuarter, true
	case p.PriceVND > 0:
		return p.PriceVND * int64(months), UsageTermMonth, true
	}
	return 0, "", false
}

// UsageSignupPlanSettingKey names the personal plan every newly created
// account receives (empty = none); UsageSignupPlanDaysSettingKey how many
// days that gift lasts (0 = no end date). SuperAdmin sets both at runtime.
const (
	UsageSignupPlanSettingKey     = "usage.signup_plan_id"
	UsageSignupPlanDaysSettingKey = "usage.signup_plan_days"
	UsageSignupPlanDaysDefault    = 30
)

// UsageSubscription is one row of usage_subscriptions.
type UsageSubscription struct {
	ID             string       `json:"id"              gorm:"primaryKey;type:varchar(36)"`
	ScopeType      string       `json:"scope_type"      gorm:"type:varchar(16)"`
	ScopeID        string       `json:"scope_id"        gorm:"type:varchar(64)"`
	PlanID         string       `json:"plan_id"         gorm:"type:varchar(36)"`
	Plan           *UsagePlan   `json:"plan,omitempty"  gorm:"foreignKey:PlanID"`
	Mode           string       `json:"mode"            gorm:"type:varchar(16);default:'pool'"`
	Seats          int          `json:"seats"`
	LimitsOverride *UsageLimits `json:"limits_override" gorm:"type:jsonb"`
	StartsAt       time.Time    `json:"starts_at"`
	EndsAt         *time.Time   `json:"ends_at"`
	Status         string       `json:"status"          gorm:"type:varchar(16);default:'active'"`
	Note           string       `json:"note"            gorm:"type:text"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`

	// CycleAnchor starts the quota cycles (usage_cycle.go) when set,
	// StartsAt otherwise: a lapsed subscription brought back restarts them.
	// CycleCarryFrom is where the window starts, until CycleCarryUntil, when
	// this subscription replaced a current paid one: its usage so far counts
	// until the replaced one's cycle would have ended. All three are set by
	// the services only.
	CycleAnchor     *time.Time `json:"-"`
	CycleCarryFrom  *time.Time `json:"-"`
	CycleCarryUntil *time.Time `json:"-"`
}

// TableName returns the table name.
func (UsageSubscription) TableName() string { return "usage_subscriptions" }

// EffectiveLimits are the subscription's override when set, else the plan's.
func (s *UsageSubscription) EffectiveLimits() UsageLimits {
	if s.LimitsOverride != nil {
		return *s.LimitsOverride
	}
	if s.Plan != nil {
		return s.Plan.Limits
	}
	return nil
}

// IsCurrentAt reports whether the subscription is active and inside its
// period at t.
func (s *UsageSubscription) IsCurrentAt(t time.Time) bool {
	if s == nil || s.Status != UsageSubscriptionActive {
		return false
	}
	if !s.StartsAt.IsZero() && t.Before(s.StartsAt) {
		return false
	}
	if s.EndsAt != nil && !t.Before(*s.EndsAt) {
		return false
	}
	return true
}

// UsageSeat is one row of usage_seats.
type UsageSeat struct {
	SubscriptionID string    `json:"subscription_id" gorm:"primaryKey;type:varchar(36)"`
	UserID         string    `json:"user_id"         gorm:"primaryKey;type:varchar(36)"`
	AssignedBy     string    `json:"assigned_by"     gorm:"type:varchar(36)"`
	AssignedAt     time.Time `json:"assigned_at"`
}

// TableName returns the table name.
func (UsageSeat) TableName() string { return "usage_seats" }

// UsageLimitStatus is one limit of an entitlement next to what has been
// used in the current period.
type UsageLimitStatus struct {
	Metric    string `json:"metric"`
	Period    string `json:"period"`
	PeriodKey string `json:"period_key"`
	Limit     int64  `json:"limit"`
	Used      int64  `json:"used"`
	Remaining int64  `json:"remaining"`
	Exhausted bool   `json:"exhausted"`
	// PeriodStart is when the counted period started (a month limit's
	// quota cycle, see usage_cycle.go), ResetsAt when the limit counts
	// again (the cycle's end; the next Vietnam midnight for a day limit).
	PeriodStart *time.Time `json:"period_start,omitempty"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
}

// UsageEntitlement is what governs a caller's turns right now: the
// subscription found for the organization (source "tenant") or, failing
// that, for the person (source "user"), with its limits and consumption.
type UsageEntitlement struct {
	Source         string `json:"source"`
	SubscriptionID string `json:"subscription_id"`
	PlanID         string `json:"plan_id"`
	PlanCode       string `json:"plan_code"`
	PlanName       string `json:"plan_name"`
	Mode           string `json:"mode"`
	Seats          int    `json:"seats,omitempty"`
	// HasSeat is meaningful in seat mode only: whether the caller holds one.
	HasSeat bool `json:"has_seat"`
	// CountedScope is the scope whose counters the limits are checked
	// against ("tenant" in pool mode, "user" in seat mode or for a
	// personal subscription).
	CountedScope string `json:"counted_scope"`
	// CounterScopeType / CounterScopeID name the counter rows the limits
	// were read from (the guest scope for a Guest's turns).
	CounterScopeType string     `json:"-"`
	CounterScopeID   string     `json:"-"`
	EndsAt           *time.Time `json:"ends_at,omitempty"`
	Expired          bool       `json:"expired"`
	// NotStarted: Expired because the package starts later (StartsAt), not
	// because it ended; the refusal is the same, the wording is not.
	NotStarted bool               `json:"not_started,omitempty"`
	StartsAt   *time.Time         `json:"starts_at,omitempty"`
	Limits     []UsageLimitStatus `json:"limits"`
	// Features are the plan's per-turn and per-session caps (zero =
	// unlimited); see UsagePlanFeatures.
	Features UsagePlanFeatures `json:"features"`
	// LapsedTenant is the Tổ chức package that ended (or has not started)
	// while the caller's own package stands in for it; nil otherwise. It
	// lets a Tenant Admin still see that the Tổ chức needs a renewal.
	LapsedTenant *UsageLapsedPackage `json:"lapsed_tenant,omitempty"`

	// CycleWindow is the span the month limits were counted over; the
	// reservations re-read the counters over the same one.
	CycleWindow UsageCycleWindow `json:"-"`
}

// UsageLapsedPackage names a package that no longer applies.
type UsageLapsedPackage struct {
	SubscriptionID string     `json:"subscription_id"`
	PlanID         string     `json:"plan_id"`
	PlanName       string     `json:"plan_name"`
	EndsAt         *time.Time `json:"ends_at,omitempty"`
	// NotStarted: the package starts later rather than having ended.
	NotStarted bool `json:"not_started,omitempty"`
}

// UsageDenialReason labels why a turn was refused (error details).
const (
	UsageDenialNoSubscription = "no_subscription"
	UsageDenialExpired        = "expired"
	UsageDenialNoSeat         = "no_seat"
	UsageDenialLimit          = "limit_exhausted"
	// UsageDenialNoPersonalPackage: a member in "Cá nhân" (their own space)
	// holds no package of their own — the guest plan does not apply to
	// members there, and the organization's package pays only inside it.
	UsageDenialNoPersonalPackage = "no_personal_package"
	// UsageDenialSessionLimit: the session used up a per-session cap; a new
	// session seeded with this one's summary carries on (POST
	// /sessions/:id/continue).
	UsageDenialSessionLimit = "session_limit"
	// UsageDenialMCPDailyLimit: the person's charged MCP tokens today
	// reached the plan's mcp.daily_tokens.
	UsageDenialMCPDailyLimit = "mcp_daily_limit"
	// UsageDenialLimitReserved: what is left of a limit is held for turns
	// still running (their tokens are not counted yet); retry when they
	// finish.
	UsageDenialLimitReserved = "limit_reserved"

	// UsagePeriodSession is the Period of a session_limit denial.
	UsagePeriodSession = "session"
)

// UsageDenial is the details payload of the 429 returned by the guard.
type UsageDenial struct {
	Reason string `json:"reason"`
	Metric string `json:"metric,omitempty"`
	Period string `json:"period,omitempty"`
	Limit  int64  `json:"limit,omitempty"`
	Used   int64  `json:"used,omitempty"`
	// SessionID is the capped session (session_limit only).
	SessionID string `json:"session_id,omitempty"`
	// StartsAt: an "expired" refusal of a package that has not started
	// yet, and when it starts (the reason stays "expired" for old clients).
	StartsAt *time.Time `json:"starts_at,omitempty"`
	// ResetsAt: when the limit counts again (limit_exhausted, limit_reserved).
	ResetsAt *time.Time `json:"resets_at,omitempty"`
}

// UsageSubscriptionFilter narrows a subscription listing.
type UsageSubscriptionFilter struct {
	ScopeType string
	ScopeID   string
	PlanID    string
	Status    string
}

// UsageSubscriptionView is a subscription as the admin page shows it: with
// its plan, the name of what it covers and this month's consumption of the
// scope whose counters it governs.
type UsageSubscriptionView struct {
	*UsageSubscription
	ScopeName string `json:"scope_name"`
	Current   bool   `json:"current"`
	// NotStarted: not current because it starts later (StartsAt), not
	// because it ended.
	NotStarted bool               `json:"not_started,omitempty"`
	Limits     []UsageLimitStatus `json:"limit_status"`
	SeatsUsed  int64              `json:"seats_used"`
}

// UsageTenantOverview lists one organization next to its subscription so the
// admin page can assign plans to organizations that have none.
type UsageTenantOverview struct {
	TenantID     uint64                 `json:"tenant_id"`
	TenantName   string                 `json:"tenant_name"`
	Subscription *UsageSubscriptionView `json:"subscription,omitempty"`
	Month        UsagePeriodTotals      `json:"month"`
	Today        UsagePeriodTotals      `json:"today"`
}

// UsageTenantUsage is what an organization's members see of its package: the
// subscription with consumption, and in seat mode who holds a seat.
type UsageTenantUsage struct {
	Enforced     bool                   `json:"enforced"`
	Subscription *UsageSubscriptionView `json:"subscription,omitempty"`
	Seats        []*UsageSeat           `json:"seats"`
	// Addons are the specialist agents the subscription holds (current
	// rights, with their end).
	Addons []*UsageSubscriptionAddon `json:"addons"`
	// EndedAddons are the add-ons whose right ended within the last
	// UsageAddonEndedNoticeDays while the subscription goes on: the Tenant
	// Admin's "buy it again" banner.
	EndedAddons []*UsageSubscriptionAddon `json:"ended_addons"`
}

// UsageAddonEndedNoticeDays is how long after an add-on ends (while its
// subscription goes on) the organization still sees it as ended.
const UsageAddonEndedNoticeDays = 7
