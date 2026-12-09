package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// usageBillingService implements interfaces.UsageBillingService.
type usageBillingService struct {
	repo     interfaces.UsageBillingRepository
	plans    interfaces.UsagePlanService
	planRepo interfaces.UsagePlanRepository
	tenants  interfaces.TenantRepository
	users    interfaces.UserRepository
	settings interfaces.SystemSettingService
	// referrals holds, releases and earns referral reward balances with
	// the order changes (nil = no referral rewards).
	referrals interfaces.ReferralLedger
	now       func() time.Time
}

// NewUsageBillingService creates the service.
func NewUsageBillingService(
	repo interfaces.UsageBillingRepository,
	plans interfaces.UsagePlanService,
	planRepo interfaces.UsagePlanRepository,
	tenants interfaces.TenantRepository,
	users interfaces.UserRepository,
	settings interfaces.SystemSettingService,
	referrals interfaces.ReferralLedger,
) interfaces.UsageBillingService {
	return &usageBillingService{
		repo: repo, plans: plans, planRepo: planRepo, tenants: tenants, users: users,
		settings: settings, referrals: referrals, now: time.Now,
	}
}

const (
	usageOrderMaxMonths = 36
	usageOrderMaxSeats  = 10000
	// usageOrderCodeAlphabet avoids 0/O and 1/I so the code survives a
	// hand-typed transfer description.
	usageOrderCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

func (s *usageBillingService) BillingInfo(ctx context.Context) *types.UsageBillingInfo {
	info := &types.UsageBillingInfo{
		BankBIN:         strings.TrimSpace(s.settings.GetString(ctx, types.BillingBankBINSettingKey, "", "")),
		BankName:        strings.TrimSpace(s.settings.GetString(ctx, types.BillingBankNameSettingKey, "", "")),
		BankAccountNo:   strings.TrimSpace(s.settings.GetString(ctx, types.BillingBankAccountNoSettingKey, "", "")),
		BankAccountName: strings.TrimSpace(s.settings.GetString(ctx, types.BillingBankAccountNameSettingKey, "", "")),
		OrderTTLMinutes: s.settings.GetInt(ctx, types.BillingOrderTTLMinutesSettingKey, "", types.DefaultBillingOrderTTLMinutes),
		Contact:         strings.TrimSpace(s.settings.GetString(ctx, types.BillingContactSettingKey, "", "")),
		SellerName:      strings.TrimSpace(s.settings.GetString(ctx, types.BillingSellerNameSettingKey, "", "")),
		SellerTaxCode:   strings.TrimSpace(s.settings.GetString(ctx, types.BillingSellerTaxCodeSettingKey, "", "")),
		SellerAddress:   strings.TrimSpace(s.settings.GetString(ctx, types.BillingSellerAddressSettingKey, "", "")),
	}
	info.Enabled = info.BankAccountNo != ""
	return info
}

func (s *usageBillingService) PurchasablePlans(ctx context.Context, scopeKind string) ([]*types.UsagePlanOffer, error) {
	all, err := s.plans.ListPlans(ctx, false)
	if err != nil {
		return nil, err
	}
	// one catalogue read for every plan; only rows whose agent is still a
	// live addon agent are offered
	catalogue, err := s.planRepo.ListAgentAddons(ctx, false)
	if err != nil {
		return nil, err
	}
	included := includedPlanAgents(ctx, s.planRepo)
	live, err := s.planRepo.LiveAddonAgents(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*types.UsagePlanOffer, 0, len(all))
	for _, p := range all {
		if scopeKind != "" && p.ScopeKind != scopeKind {
			continue
		}
		if !p.SoldOnline() {
			continue
		}
		// basic agents, then the specialist agents this plan includes
		agents := append(append([]types.UsagePlanAgent{}, included...), planOwnAgents(p, live)...)
		offer := &types.UsagePlanOffer{
			UsagePlan:      p,
			IncludedAgents: agents,
			Addons:         []types.UsagePlanAddonOffer{},
		}
		for _, a := range catalogue {
			if !a.IsActive || !a.AgentAvailable || !a.PlanIDs.Includes(p.ID) || p.IncludesAgent(a.AgentID) {
				continue
			}
			offer.Addons = append(offer.Addons, types.UsagePlanAddonOffer{
				AgentID:     a.AgentID,
				Name:        a.AgentName,
				Description: a.Description,
				PriceVND:    a.PriceVND,
				PerSeat:     p.Mode == types.UsageModeSeat,
			})
		}
		out = append(out, offer)
	}
	return out, nil
}

// SignupGift describes the package GrantSignupPlan hands a new account, for
// the public pricing page. It applies GrantSignupPlan's rules — a set,
// active, personal plan — so the page never promises a gift sign-up would
// not give.
func (s *usageBillingService) SignupGift(ctx context.Context) (*types.UsageSignupGift, error) {
	if s.settings == nil || s.planRepo == nil {
		return nil, nil
	}
	planID := strings.TrimSpace(s.settings.GetString(ctx, types.UsageSignupPlanSettingKey, "", ""))
	if planID == "" {
		return nil, nil
	}
	plan, err := s.planRepo.GetPlan(ctx, planID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if plan == nil || !plan.IsActive || plan.ScopeKind != types.UsagePlanScopeUser {
		return nil, nil
	}
	days := s.settings.GetInt(ctx, types.UsageSignupPlanDaysSettingKey, "", types.UsageSignupPlanDaysDefault)
	if days < 0 {
		days = types.UsageSignupPlanDaysDefault
	}
	live, err := s.planRepo.LiveAddonAgents(ctx)
	if err != nil {
		return nil, err
	}
	agents := append(append([]types.UsagePlanAgent{}, includedPlanAgents(ctx, s.planRepo)...), planOwnAgents(plan, live)...)
	limits := plan.Limits
	if limits == nil {
		limits = types.UsageLimits{}
	}
	return &types.UsageSignupGift{
		Name:           plan.Name,
		Limits:         limits,
		Days:           min(days, 3650),
		IncludedAgents: agents,
	}, nil
}

// quote prices req for scopeID; when strict, an unusable promo code is an
// error rather than a note on the quote.
func (s *usageBillingService) quote(
	ctx context.Context, req types.UsageQuoteRequest, scopeID string, strict bool,
) (*types.UsageQuote, *types.UsagePromoCode, error) {
	if req.ScopeType != types.UsageScopeTenant && req.ScopeType != types.UsageScopeUser {
		return nil, nil, apperrors.NewBadRequestError("scope_type must be tenant or user")
	}
	switch req.Kind {
	case "", types.UsageOrderKindPlan:
		req.Kind = types.UsageOrderKindPlan
	case types.UsageOrderKindAddon:
		q, err := s.quoteAddonOnly(ctx, req, scopeID)
		if err != nil {
			return nil, nil, err
		}
		if !addonOrderPromoAllowed() {
			req.PromoCode = ""
		}
		promo, err := s.applyPromo(ctx, q, req.PromoCode, strict)
		return q, promo, err
	case types.UsageOrderKindSeats:
		q, err := s.quoteSeatsOnly(ctx, req, scopeID)
		if err != nil {
			return nil, nil, err
		}
		// promo codes: the rule of the add-on-only (mid-term) orders
		if !addonOrderPromoAllowed() {
			req.PromoCode = ""
		}
		promo, err := s.applyPromo(ctx, q, req.PromoCode, strict)
		return q, promo, err
	default:
		return nil, nil, apperrors.NewBadRequestError("kind must be plan, addon or seats")
	}
	plan, err := s.plans.GetPlan(ctx, strings.TrimSpace(req.PlanID))
	if err != nil {
		return nil, nil, err
	}
	if !plan.IsActive || !plan.SoldOnline() {
		return nil, nil, apperrors.NewBadRequestError("this plan is not sold online").
			WithDetails(map[string]string{"reason": "plan_not_sold"})
	}
	if plan.ScopeKind != req.ScopeType {
		return nil, nil, apperrors.NewBadRequestError(fmt.Sprintf("plan %s is a %s plan", plan.Code, plan.ScopeKind))
	}
	if req.Months <= 0 {
		req.Months = 1
	}
	if req.Months > usageOrderMaxMonths {
		return nil, nil, apperrors.NewBadRequestError(fmt.Sprintf("months must be at most %d", usageOrderMaxMonths))
	}
	termTotal, term, ok := plan.PriceForMonths(req.Months)
	if !ok {
		return nil, nil, apperrors.NewBadRequestError(fmt.Sprintf(
			"plan %s is not sold for %d months", plan.Code, req.Months,
		)).WithDetails(map[string]string{"reason": "term_not_sold"})
	}
	// UnitPriceVND stays a per-month (per-seat) price: the average month
	// of the chosen term, rounded up; seat proration charges by it.
	unit := (termTotal + int64(req.Months) - 1) / int64(req.Months)
	q := &types.UsageQuote{Plan: plan, Mode: plan.Mode, Months: req.Months, UnitPriceVND: unit, BillingTerm: term}
	if plan.PriceVND > 0 && term != types.UsageTermMonth {
		q.SavingsVND = plan.PriceVND*int64(req.Months) - termTotal
		if q.SavingsVND < 0 {
			q.SavingsVND = 0
		}
	}
	if plan.ScopeKind == types.UsageScopeTenant && plan.Mode == types.UsageModeSeat {
		if req.Seats <= 0 {
			return nil, nil, apperrors.NewBadRequestError("seat plans need seats > 0")
		}
		if req.Seats > usageOrderMaxSeats {
			return nil, nil, apperrors.NewBadRequestError(fmt.Sprintf("seats must be at most %d", usageOrderMaxSeats))
		}
		q.Seats = req.Seats
		q.SubtotalVND = termTotal * int64(req.Seats)
		q.SavingsVND *= int64(req.Seats)
		if err := s.priceSeatRenewal(ctx, q, scopeID); err != nil {
			return nil, nil, err
		}
	} else {
		q.Mode = types.UsageModePool
		q.SubtotalVND = termTotal
	}
	q.Kind = types.UsageOrderKindPlan
	if err := s.priceAddonsWithPlan(ctx, q, req.AddonAgentIDs, req.KeepAddonAgentIDs, scopeID); err != nil {
		return nil, nil, err
	}
	if err := s.pricePlanChange(ctx, q, scopeID); err != nil {
		return nil, nil, err
	}
	promo, err := s.applyPromo(ctx, q, req.PromoCode, strict)
	return q, promo, err
}

// applyPromo discounts what is left to pay (plan and add-ons, after a plan
// change credit) with code; when strict, an unusable code is an error
// rather than a note.
func (s *usageBillingService) applyPromo(
	ctx context.Context, q *types.UsageQuote, rawCode string, strict bool,
) (*types.UsagePromoCode, error) {
	base := q.SubtotalVND - q.CreditVND
	if base < 0 {
		base = 0
	}
	q.TotalVND = base
	code := types.NormalizeUsagePromoCode(rawCode)
	if code == "" {
		return nil, nil
	}
	q.PromoCode = code
	p, err := s.repo.GetPromoByCode(ctx, code)
	if err != nil {
		return nil, err
	}
	ok, reason := p.AppliesTo(q.Plan.ID, s.now())
	if !ok {
		if strict {
			return nil, apperrors.NewBadRequestError("promo code cannot be used").WithDetails(map[string]string{"reason": reason})
		}
		q.PromoError = reason
		return nil, nil
	}
	q.PromoName = p.Name
	q.DiscountVND = p.Discount(base)
	q.TotalVND = base - q.DiscountVND
	return p, nil
}

// usageProrationDaysPerMonth turns a monthly seat price into a daily one
// for the time left on a period.
const usageProrationDaysPerMonth = 30

// priceSeatRenewal applies the seat rules of an order that will extend the
// scope's current subscription (see apply): fewer seats than it has are
// refused, since the extension would cover every seat; added seats also
// pay for the days left on the current period, since they start now.
func (s *usageBillingService) priceSeatRenewal(ctx context.Context, q *types.UsageQuote, scopeID string) error {
	if scopeID == "" {
		return nil
	}
	cur, err := s.planRepo.GetActiveSubscription(ctx, q.Plan.ScopeKind, scopeID)
	if err != nil {
		return err
	}
	now := s.now()
	if !renewsSubscription(cur, q.Plan.ID, types.UsageModeSeat, now) {
		return nil
	}
	q.CurrentSeats = cur.Seats
	priced := cur.Seats
	q.PricedSeats = &priced
	if q.Seats < cur.Seats {
		return apperrors.NewBadRequestError(fmt.Sprintf(
			"the current subscription has %d seats; a renewal must cover at least that many", cur.Seats,
		)).WithDetails(map[string]interface{}{"reason": "seats_below_current", "current_seats": cur.Seats})
	}
	if q.Seats == cur.Seats || cur.EndsAt == nil || !cur.EndsAt.After(now) {
		return nil
	}
	// Vietnamese calendar days left, a started day counting (usage_calendar.go)
	days := types.CalendarDaysVN(now, *cur.EndsAt)
	added := int64(q.Seats - cur.Seats)
	q.ProratedDays = days
	// rounded up: a partial đồng is not given away
	q.ProrationVND = (q.UnitPriceVND*added*int64(days) + usageProrationDaysPerMonth - 1) / usageProrationDaysPerMonth
	q.SubtotalVND += q.ProrationVND
	return nil
}

// renewsSubscription reports whether an order of planID/mode extends cur
// rather than starting a new subscription.
func renewsSubscription(cur *types.UsageSubscription, planID, mode string, now time.Time) bool {
	return cur != nil && cur.PlanID == planID && cur.Mode == mode && cur.IsCurrentAt(now)
}

func (s *usageBillingService) Quote(ctx context.Context, req types.UsageQuoteRequest, scopeID string) (*types.UsageQuote, error) {
	q, _, err := s.quote(ctx, req, strings.TrimSpace(scopeID), false)
	if err != nil {
		return nil, err
	}
	if err := s.applyReward(ctx, q, req.CallerUserID, req.UseReward); err != nil {
		return nil, err
	}
	return q, nil
}

// applyReward pays part of what is left (after the credit and the promo
// code) with userID's referral reward balance when use is set: at most
// referral.spend_max_percent of the total, at most the balance. The
// balance and the most the order may take are always filled for the page.
func (s *usageBillingService) applyReward(ctx context.Context, q *types.UsageQuote, userID string, use bool) error {
	if s.referrals == nil || userID == "" || types.IsSyntheticUserID(userID) {
		return nil
	}
	balance, err := s.referrals.SpendableBalance(ctx, userID)
	if err != nil {
		if use {
			return err
		}
		// the balance only informs the page: a failed read never blocks
		// a quote or an order that does not use it
		logger.Warnf(ctx, "[Billing] reading the reward balance of %s failed: %v", userID, err)
		return nil
	}
	q.RewardBalanceVND = balance
	limit := mulDivFloor(q.TotalVND, s.referrals.SpendMaxPercent(ctx), 100)
	q.RewardMaxVND = min(balance, limit)
	if use && q.RewardMaxVND > 0 {
		q.RewardVND = q.RewardMaxVND
		q.TotalVND -= q.RewardVND
	}
	return nil
}

func newUsageOrderCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	var sb strings.Builder
	sb.WriteString("WR")
	for _, x := range b {
		sb.WriteByte(usageOrderCodeAlphabet[int(x)%len(usageOrderCodeAlphabet)])
	}
	return sb.String(), nil
}

func (s *usageBillingService) CreateOrder(
	ctx context.Context, req types.UsageQuoteRequest, scopeID, createdBy string,
) (*types.UsageOrderView, error) {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return nil, apperrors.NewBadRequestError("scope_id is required")
	}
	invoice, err := normalizeInvoiceRequest(req.Invoice)
	if err != nil {
		return nil, err
	}
	// an expired order no longer blocks a new one (same add-on, a plan
	// order asking for confirmation) nor holds its promo use
	if err := s.expireDue(ctx); err != nil {
		return nil, err
	}
	q, promo, err := s.quote(ctx, req, scopeID, true)
	if err != nil {
		return nil, err
	}
	// the creator's own reward balance (re-checked under their lock below)
	if err := s.applyReward(ctx, q, createdBy, req.UseReward); err != nil {
		return nil, err
	}
	now := s.now()
	order := &types.UsageOrder{
		ID:            uuid.New().String(),
		ScopeType:     req.ScopeType,
		ScopeID:       scopeID,
		PlanID:        q.Plan.ID,
		PlanName:      q.Plan.Name,
		Mode:          q.Mode,
		Seats:         q.Seats,
		Months:        q.Months,
		BillingTerm:   q.BillingTerm,
		UnitPriceVND:  q.UnitPriceVND,
		SubtotalVND:   q.SubtotalVND,
		PromoCode:     q.PromoCode,
		DiscountVND:   q.DiscountVND,
		RewardVND:     q.RewardVND,
		TotalVND:      q.TotalVND,
		Status:        types.UsageOrderPending,
		PaymentMethod: types.UsagePaymentBankTransfer,
		CreatedBy:     createdBy,
		Note:          strings.TrimSpace(req.Note),
		Kind:          q.Kind,
		Addons:        q.Addons,
		CreditVND:     q.CreditVND,
		CreditLines:   q.CreditLines,
		ProrationVND:  q.ProrationVND,
		ProratedDays:  q.ProratedDays,
		SavingsVND:    q.SavingsVND,
		PricedSeats:   q.PricedSeats,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if q.TargetSubscriptionID != "" {
		target := q.TargetSubscriptionID
		order.TargetSubscriptionID = &target
	}
	if q.Kind == types.UsageOrderKindSeats && q.SubscriptionEndsAt != nil {
		e := *q.SubscriptionEndsAt
		order.TargetEndsAt = &e
	}
	if q.Replaces != nil {
		id := q.Replaces.SubscriptionID
		order.ReplacesSubscriptionID = &id
		if q.Replaces.EndsAt != nil {
			e := *q.Replaces.EndsAt
			order.ReplacesEndsAt = &e
		}
	}
	if promo != nil {
		id := promo.ID
		order.PromoCodeID = &id
	}
	if invoice != nil {
		order.SetInvoiceDetails(*invoice)
	}
	order.ExpiresAt = s.paymentDeadline(ctx, order.TotalVND, now)
	// The promo use is reserved in the order's transaction: the code's last
	// use goes to one order only, and a failed insert gives it back.
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		// one pending order per add-on and scope, and no second plan order
		// unconfirmed (checked under the scope lock, so two tabs cannot
		// both pass)
		if len(order.Addons) > 0 || order.Kind != types.UsageOrderKindAddon {
			if err := s.repo.LockScope(ctx, order.ScopeType, order.ScopeID); err != nil {
				return err
			}
		}
		if order.Kind == types.UsageOrderKindPlan && !req.ConfirmDuplicate {
			if err := s.refusePendingPlanOrder(ctx, order.ScopeType, order.ScopeID, true); err != nil {
				return err
			}
		}
		// one seat order at a time (no override: the next is priced on the
		// seats the first adds), and none beside a pending plan order of the
		// scope either way: each is priced on the seats the other changes
		// (review H1/H2; no confirm_duplicate override for this cross case)
		if order.Kind == types.UsageOrderKindSeats {
			if err := s.refusePendingSeatOrder(ctx, order.ScopeType, order.ScopeID); err != nil {
				return err
			}
			if err := s.refusePendingPlanOrder(ctx, order.ScopeType, order.ScopeID, false); err != nil {
				return err
			}
		}
		if seatSensitivePlanOrder(order) {
			if err := s.refusePendingSeatOrder(ctx, order.ScopeType, order.ScopeID); err != nil {
				return err
			}
		}
		// a seat order's add-on lines only pay the new seats (seats_only)
		if len(order.Addons) > 0 && order.Kind != types.UsageOrderKindSeats {
			if err := s.refusePendingAddons(ctx, order.ScopeType, order.ScopeID, order.Addons); err != nil {
				return err
			}
		}
		if promo != nil {
			ok, err := s.repo.ReservePromoUse(ctx, promo.ID)
			if err != nil {
				return err
			}
			if !ok {
				return apperrors.NewBadRequestError("promo code cannot be used").
					WithDetails(map[string]string{"reason": "promo_exhausted"})
			}
		}
		// A code collision is astronomically unlikely but cheap to retry;
		// each attempt is a savepoint so a failed insert leaves the
		// transaction usable.
		for attempt := 0; attempt < 5; attempt++ {
			code, err := newUsageOrderCode()
			if err != nil {
				return err
			}
			order.OrderCode = code
			err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
				return s.repo.CreateOrder(ctx, order)
			})
			if err == nil {
				break
			}
			if !isUniqueViolation(err) || attempt == 4 {
				return err
			}
		}
		// the reward balance the order uses is held like the promo use:
		// under the buyer's lock, refused when it no longer covers it
		if order.RewardVND > 0 && s.referrals != nil {
			return s.referrals.HoldForOrder(ctx, order)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// A 0-đồng order (a 100 % code, a free add-on) waits for a SuperAdmin
	// like any other: nothing is ever confirmed automatically (user
	// decision 19/10/2026), and the payment webhook ignores amounts ≤ 0.
	// It has no payment deadline: the buyer has nothing left to do.
	return s.view(ctx, order), nil
}

func (s *usageBillingService) expireDue(ctx context.Context) error {
	return s.repo.InTransaction(ctx, func(ctx context.Context) error {
		expired, err := s.repo.ExpirePendingOrders(ctx, s.now())
		if err != nil {
			return err
		}
		for _, o := range expired {
			if o.PromoCodeID != nil {
				if err := s.repo.AddPromoUse(ctx, *o.PromoCodeID, -1); err != nil {
					return err
				}
			}
			if err := s.releaseReward(ctx, o); err != nil {
				return err
			}
		}
		return nil
	})
}

// releaseReward gives back the reward balance a cancelled or expired order
// held (as its promo use is given back).
func (s *usageBillingService) releaseReward(ctx context.Context, o *types.UsageOrder) error {
	if o.RewardVND <= 0 || s.referrals == nil {
		return nil
	}
	return s.referrals.ReleaseForOrder(ctx, o)
}

func (s *usageBillingService) GetOrder(ctx context.Context, id string) (*types.UsageOrderView, error) {
	if err := s.expireDue(ctx); err != nil {
		return nil, err
	}
	o, err := s.repo.GetOrder(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NewNotFoundError("order not found")
	}
	if err != nil {
		return nil, err
	}
	return s.detailView(ctx, o)
}

func (s *usageBillingService) GetOrderByCode(ctx context.Context, code string) (*types.UsageOrderView, error) {
	if err := s.expireDue(ctx); err != nil {
		return nil, err
	}
	o, err := s.repo.GetOrderByCode(ctx, strings.ToUpper(strings.TrimSpace(code)))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NewNotFoundError("order not found")
	}
	if err != nil {
		return nil, err
	}
	return s.detailView(ctx, o)
}

func (s *usageBillingService) ListOrders(ctx context.Context, filter types.UsageOrderFilter) ([]*types.UsageOrderView, error) {
	if err := s.expireDue(ctx); err != nil {
		return nil, err
	}
	orders, err := s.repo.ListOrders(ctx, filter)
	if err != nil {
		return nil, err
	}
	out := make([]*types.UsageOrderView, 0, len(orders))
	for _, o := range orders {
		out = append(out, s.view(ctx, o))
	}
	if err := s.addReceived(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// getPendingOrderForUpdate locks order id in the transaction of ctx and
// checks it is still pending; verb names the refused action.
func (s *usageBillingService) getPendingOrderForUpdate(ctx context.Context, id, verb string) (*types.UsageOrder, error) {
	o, err := s.repo.GetOrderForUpdate(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NewNotFoundError("order not found")
	}
	if err != nil {
		return nil, err
	}
	if o.Status != types.UsageOrderPending {
		return nil, apperrors.NewConflictError("only pending orders can be " + verb).
			WithDetails(map[string]string{"reason": "order_not_pending"})
	}
	return o, nil
}

func (s *usageBillingService) CancelOrder(ctx context.Context, id string, force bool) (*types.UsageOrderView, error) {
	var o *types.UsageOrder
	err := s.repo.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		if o, err = s.getPendingOrderForUpdate(ctx, id, "cancelled"); err != nil {
			return err
		}
		if !force {
			if err := s.refuseCancelWithMoney(ctx, o); err != nil {
				return err
			}
		}
		o.Status = types.UsageOrderCancelled
		if err := s.repo.UpdateOrder(ctx, o); err != nil {
			return err
		}
		if o.PromoCodeID != nil {
			if err := s.repo.AddPromoUse(ctx, *o.PromoCodeID, -1); err != nil {
				return err
			}
		}
		return s.releaseReward(ctx, o)
	})
	if err != nil {
		return nil, err
	}
	return s.view(ctx, o), nil
}

// ConfirmOrder settles an order in one transaction: the order row is
// locked and must still be pending, the subscription change and the paid
// status commit together. A failure rolls everything back, so the next
// confirmation applies the order once, and a second confirmation finds it
// paid.
func (s *usageBillingService) ConfirmOrder(ctx context.Context, id, confirmedBy string) (*types.UsageOrderView, error) {
	var o *types.UsageOrder
	var earned *types.ReferralLedgerEntry
	err := s.repo.InTransaction(ctx, func(ctx context.Context) error {
		earned = nil
		var err error
		if o, err = s.getPendingOrderForUpdate(ctx, id, "confirmed"); err != nil {
			return err
		}
		if err := s.repo.LockScope(ctx, o.ScopeType, o.ScopeID); err != nil {
			return err
		}
		now := s.now()
		subID, err := s.apply(ctx, o, now)
		if err != nil {
			return err
		}
		o.Status = types.UsageOrderPaid
		o.PaidAt = &now
		o.ConfirmedBy = confirmedBy
		o.SubscriptionID = &subID
		if err := s.repo.UpdateOrder(ctx, o); err != nil {
			return err
		}
		// the referrer of the buyer earns their reward (a savepoint: a
		// failure there is logged and never blocks the confirmation)
		if s.referrals != nil {
			earned = s.referrals.EarnForOrder(ctx, o)
		}
		// the payment checker marks the transfers it confirmed with itself
		// (confirmPaid); a SuperAdmin's confirmation settles the money the
		// order was holding, so it no longer shows as refused
		if strings.HasPrefix(confirmedBy, paymentConfirmedByPrefix) {
			return nil
		}
		return s.settleHeldPayments(ctx, o.ID, usagePaymentAdminConfirmedReason)
	})
	if err != nil {
		return nil, err
	}
	if earned != nil {
		s.referrals.NotifyEarned(ctx, earned)
	}
	return s.view(ctx, o), nil
}

// apply turns a paid order into subscription time: the scope's current
// subscription of the same plan is extended, otherwise a new one starts
// now and replaces whatever the scope had (its unused paid days were
// credited on the order, its seats and kept add-ons move over).
func (s *usageBillingService) apply(ctx context.Context, o *types.UsageOrder, now time.Time) (string, error) {
	switch o.Kind {
	case types.UsageOrderKindAddon:
		return s.applyAddonOrder(ctx, o, now)
	case types.UsageOrderKindSeats:
		return s.applySeatsOrder(ctx, o, now)
	}
	cur, err := s.planRepo.GetActiveSubscription(ctx, o.ScopeType, o.ScopeID)
	if err != nil {
		return "", err
	}
	// a plan change was credited against the package it replaces
	if err := refuseReplacedMoved(o, cur, now); err != nil {
		return "", err
	}
	// the added seats were charged for a held right up to its end then
	if err := s.refuseExtendedSeatLines(ctx, o, cur, now); err != nil {
		return "", err
	}
	if renewsSubscription(cur, o.PlanID, o.Mode, now) {
		// priced on another seat count (a seat order added seats since):
		// the added seats would be charged twice (review H1)
		if o.PricedSeats != nil && cur.Seats != *o.PricedSeats {
			return "", seatsChangedError(o, cur)
		}
		// legacy orders without PricedSeats: the order paid for o.Seats
		// only (its quote refused fewer seats than the subscription had);
		// seats added since then would be extended for free
		if o.Mode == types.UsageModeSeat && o.Seats < cur.Seats {
			return "", apperrors.NewConflictError(fmt.Sprintf(
				"the subscription now has %d seats but order %s pays for %d; cancel it and order again",
				cur.Seats, o.OrderCode, o.Seats))
		}
		if err := refuseMovedSubscription(o, cur); err != nil {
			return "", err
		}
		held, err := s.planRepo.ListSubscriptionAddons(ctx, cur.ID)
		if err != nil {
			return "", err
		}
		oldEnd := cur.EndsAt
		from := now
		if cur.EndsAt != nil && cur.EndsAt.After(now) {
			from = *cur.EndsAt
		} else {
			// the paid period starts now: so do its quota cycles
			cur.CycleAnchor, cur.CycleCarryFrom, cur.CycleCarryUntil = timePtr(now), nil, nil
		}
		ends := types.SubscriptionEndVN(from, o.Months)
		cur.EndsAt = &ends
		o.PeriodStartsAt, o.ResultEndsAt = timePtr(from), timePtr(ends)
		if o.Mode == types.UsageModeSeat && o.Seats > cur.Seats {
			cur.Seats = o.Seats
		}
		cur.Note = appendOrderNote(cur.Note, o.OrderCode)
		if err := s.planRepo.UpdateSubscription(ctx, cur); err != nil {
			return "", err
		}
		// the renewal extends the add-ons it pays for; the others keep
		// their paid end
		if err := s.freezeUnrenewedAddons(ctx, cur, o, oldEnd, held); err != nil {
			return "", err
		}
		heldBy := map[string]*types.UsageSubscriptionAddon{}
		for _, h := range held {
			// a right without an end ran with the subscription, i.e. to
			// the end before this extension
			if h.EndsAt == nil && oldEnd != nil {
				e := *oldEnd
				h.EndsAt = &e
			}
			heldBy[h.AgentID] = h
		}
		if err := s.grantOrderAddons(ctx, o, cur, now, heldBy); err != nil {
			return "", err
		}
		return cur.ID, nil
	}
	ends := types.SubscriptionEndVN(now, o.Months)
	o.PeriodStartsAt, o.ResultEndsAt = timePtr(now), timePtr(ends)
	sub := &types.UsageSubscription{
		ScopeType: o.ScopeType,
		ScopeID:   o.ScopeID,
		PlanID:    o.PlanID,
		Mode:      o.Mode,
		Seats:     o.Seats,
		StartsAt:  now,
		EndsAt:    &ends,
		Status:    types.UsageSubscriptionActive,
		Note:      appendOrderNote("", o.OrderCode),
	}
	// the subscription being replaced, as it was before CreateSubscription
	// cancels it
	var replaced *types.UsageSubscription
	if cur != nil && cur.IsCurrentAt(now) {
		c := *cur
		replaced = &c
	}
	v, err := s.plans.CreateSubscription(ctx, sub)
	if err != nil {
		return "", err
	}
	// a seat plan keeps the seats assigned on the previous one (lapsed or
	// replaced), so members are not refused right after the payment
	if err := s.carrySeats(ctx, cur, v.UsageSubscription); err != nil {
		return "", err
	}
	// a plan change keeps the add-ons already paid for (to their paid end)
	if err := s.carryAddonsOver(ctx, replaced, v.UsageSubscription, o, now); err != nil {
		return "", err
	}
	if err := s.grantOrderAddons(ctx, o, v.UsageSubscription, now, nil); err != nil {
		return "", err
	}
	return v.ID, nil
}

// timePtr is a pointer to a copy of t.
func timePtr(t time.Time) *time.Time { return &t }

func appendOrderNote(note, code string) string {
	tag := "order " + code
	if strings.TrimSpace(note) == "" {
		return tag
	}
	return note + "; " + tag
}

func (s *usageBillingService) view(ctx context.Context, o *types.UsageOrder) *types.UsageOrderView {
	v := &types.UsageOrderView{UsageOrder: o, TransferContent: o.OrderCode}
	v.ScopeName = s.scopeName(ctx, o.ScopeType, o.ScopeID)
	if o.Status == types.UsageOrderPending && o.TotalVND > 0 {
		v.QRURL = vietQRURL(s.BillingInfo(ctx), o.TotalVND, o.OrderCode)
	}
	return v
}

// vietQRURL builds the img.vietqr.io image for a transfer, "" when the
// receiving account is not configured or the stored BIN is not a valid
// NAPAS BIN (the page then shows the transfer details only).
func vietQRURL(info *types.UsageBillingInfo, amount int64, content string) string {
	if info == nil || !info.Enabled || !types.ValidBankBIN(info.BankBIN) {
		return ""
	}
	q := url.Values{}
	q.Set("amount", fmt.Sprintf("%d", amount))
	q.Set("addInfo", content)
	if info.BankAccountName != "" {
		q.Set("accountName", info.BankAccountName)
	}
	return fmt.Sprintf("https://img.vietqr.io/image/%s-%s-compact2.png?%s",
		url.PathEscape(info.BankBIN), url.PathEscape(info.BankAccountNo), q.Encode())
}

func (s *usageBillingService) scopeName(ctx context.Context, scopeType, scopeID string) string {
	switch scopeType {
	case types.UsageScopeTenant:
		var id uint64
		if _, err := fmt.Sscanf(scopeID, "%d", &id); err == nil && s.tenants != nil {
			if t, err := s.tenants.GetTenantByID(ctx, id); err == nil && t != nil {
				return t.Name
			}
		}
	case types.UsageScopeUser:
		if s.users != nil {
			if u, err := s.users.GetUserByID(ctx, scopeID); err == nil && u != nil {
				if u.Username != "" {
					return u.Username
				}
				return u.Email
			}
		}
	}
	return scopeID
}

// ---- promo codes (SuperAdmin) ------------------------------------------------

func normalizePromo(p *types.UsagePromoCode, now time.Time) error {
	p.Code = types.NormalizeUsagePromoCode(p.Code)
	if p.Code == "" {
		return apperrors.NewBadRequestError("code is required")
	}
	for _, r := range p.Code {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return apperrors.NewBadRequestError("code may only contain letters, digits, - and _")
		}
	}
	p.Name = strings.TrimSpace(p.Name)
	switch p.DiscountType {
	case types.UsagePromoPercent:
		if p.DiscountValue <= 0 || p.DiscountValue > 100 {
			return apperrors.NewBadRequestError("percent discount must be between 1 and 100")
		}
	case types.UsagePromoAmount:
		if p.DiscountValue <= 0 {
			return apperrors.NewBadRequestError("amount discount must be > 0")
		}
	default:
		return apperrors.NewBadRequestError("discount_type must be percent or amount")
	}
	if p.MaxUses < 0 {
		return apperrors.NewBadRequestError("max_uses must be >= 0")
	}
	if p.PlanIDs == nil {
		p.PlanIDs = types.StringArray{}
	}
	if p.StartsAt.IsZero() {
		p.StartsAt = now
	}
	if p.EndsAt != nil && !p.EndsAt.After(p.StartsAt) {
		return apperrors.NewBadRequestError("ends_at must be after starts_at")
	}
	return nil
}

func (s *usageBillingService) ListPromos(ctx context.Context, includeInactive bool) ([]*types.UsagePromoCode, error) {
	return s.repo.ListPromos(ctx, includeInactive)
}

func (s *usageBillingService) CreatePromo(ctx context.Context, p *types.UsagePromoCode) (*types.UsagePromoCode, error) {
	if err := normalizePromo(p, s.now()); err != nil {
		return nil, err
	}
	p.ID = uuid.New().String()
	p.UsedCount = 0
	p.CreatedAt = s.now()
	p.UpdatedAt = p.CreatedAt
	if err := s.repo.CreatePromo(ctx, p); err != nil {
		if isUniqueViolation(err) {
			return nil, apperrors.NewConflictError("a promo code with this code already exists")
		}
		return nil, err
	}
	return p, nil
}

func (s *usageBillingService) UpdatePromo(ctx context.Context, p *types.UsagePromoCode) (*types.UsagePromoCode, error) {
	existing, err := s.repo.GetPromo(ctx, p.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NewNotFoundError("promo code not found")
	}
	if err != nil {
		return nil, err
	}
	if err := normalizePromo(p, s.now()); err != nil {
		return nil, err
	}
	p.CreatedAt = existing.CreatedAt
	p.UsedCount = existing.UsedCount
	if err := s.repo.UpdatePromo(ctx, p); err != nil {
		if isUniqueViolation(err) {
			return nil, apperrors.NewConflictError("a promo code with this code already exists")
		}
		return nil, err
	}
	return p, nil
}

func (s *usageBillingService) DeletePromo(ctx context.Context, id string) error {
	if _, err := s.repo.GetPromo(ctx, id); errors.Is(err, gorm.ErrRecordNotFound) {
		return apperrors.NewNotFoundError("promo code not found")
	} else if err != nil {
		return err
	}
	// Orders keep the code as text, so deleting is safe for history.
	return s.repo.DeletePromo(ctx, id)
}
