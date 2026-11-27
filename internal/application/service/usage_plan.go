package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// usagePlanService implements interfaces.UsagePlanService.
type usagePlanService struct {
	repo     interfaces.UsagePlanRepository
	counters interfaces.UsageCounterRepository
	tenants  interfaces.TenantRepository
	users    interfaces.UserRepository
	members  interfaces.TenantMemberRepository
	guard    *usageGuard
	settings interfaces.SystemSettingService
	now      func() time.Time
}

// NewUsagePlanService creates the service.
func NewUsagePlanService(
	repo interfaces.UsagePlanRepository,
	counters interfaces.UsageCounterRepository,
	tenants interfaces.TenantRepository,
	users interfaces.UserRepository,
	members interfaces.TenantMemberRepository,
	guard interfaces.UsageGuard,
	settings interfaces.SystemSettingService,
) interfaces.UsagePlanService {
	g, _ := guard.(*usageGuard)
	if g == nil {
		g = &usageGuard{plans: repo, counters: counters, settings: settings, now: time.Now}
	}
	return &usagePlanService{
		repo: repo, counters: counters, tenants: tenants, users: users, members: members,
		guard: g, settings: settings, now: time.Now,
	}
}

func normalizePlan(plan *types.UsagePlan) error {
	plan.Code = strings.TrimSpace(plan.Code)
	plan.Name = strings.TrimSpace(plan.Name)
	if plan.Code == "" || plan.Name == "" {
		return apperrors.NewBadRequestError("plan code and name are required")
	}
	if plan.ScopeKind == "" {
		plan.ScopeKind = types.UsagePlanScopeTenant
	}
	if plan.ScopeKind != types.UsagePlanScopeTenant && plan.ScopeKind != types.UsagePlanScopeUser {
		return apperrors.NewBadRequestError("scope_kind must be tenant or user")
	}
	if plan.Mode == "" {
		plan.Mode = types.UsageModePool
	}
	if plan.Mode != types.UsageModePool && plan.Mode != types.UsageModeSeat {
		return apperrors.NewBadRequestError("mode must be pool or seat")
	}
	if plan.ScopeKind == types.UsagePlanScopeUser {
		plan.Mode = types.UsageModePool
	}
	if plan.PriceVND < 0 || plan.PriceQuarterVND < 0 || plan.PriceYearVND < 0 {
		return apperrors.NewBadRequestError("prices must be >= 0")
	}
	if plan.Limits == nil {
		plan.Limits = types.UsageLimits{}
	}
	if err := plan.Limits.Validate(); err != nil {
		return apperrors.NewBadRequestError(err.Error())
	}
	if len(plan.Features) == 0 || string(plan.Features) == "null" {
		plan.Features = types.JSON("{}")
	}
	// Only the known keys are checked; anything else is stored untouched.
	if _, err := types.ParseUsagePlanFeatures(plan.Features); err != nil {
		return apperrors.NewBadRequestError(err.Error())
	}
	return nil
}

func (s *usagePlanService) ListPlans(ctx context.Context, includeInactive bool) ([]*types.UsagePlan, error) {
	return s.repo.ListPlans(ctx, includeInactive)
}

func (s *usagePlanService) GetPlan(ctx context.Context, id string) (*types.UsagePlan, error) {
	plan, err := s.repo.GetPlan(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NewNotFoundError("plan not found")
	}
	return plan, err
}

// validateIncludedAgents normalizes plan.IncludedAgentIDs (trimmed, no
// blanks or duplicates, sorted, never nil) and checks each is a live custom
// agent of distribution "addon": basic agents need no inclusion, internal
// ones are never sold, built-ins are always basic. An id the plan already
// had (previous) that no longer qualifies — the agent was deleted or
// converted since — is dropped quietly so an unrelated edit still saves; a
// newly added one is refused.
func (s *usagePlanService) validateIncludedAgents(ctx context.Context, plan *types.UsagePlan, previous types.UsageAgentIDList) error {
	had := map[string]bool{}
	for _, id := range previous {
		had[id] = true
	}
	ids := plan.IncludedAgentIDs.Normalized()
	plan.IncludedAgentIDs = make(types.UsageAgentIDList, 0, len(ids))
	for _, id := range ids {
		distribution, found, err := s.repo.CustomAgentDistribution(ctx, id)
		if err != nil {
			return err
		}
		if had[id] && (!found || distribution != types.AgentDistributionAddon) {
			continue
		}
		if !found {
			return apperrors.NewBadRequestError(fmt.Sprintf("included agent %q does not exist", id)).
				WithDetails(map[string]string{"reason": "included_agent_not_found", "agent_id": id})
		}
		if distribution != types.AgentDistributionAddon {
			return apperrors.NewBadRequestError(
				"chỉ trợ lý có cách phân phối Chuyên ngành (addon) mới có sẵn trong gói được").
				WithDetails(map[string]string{"reason": "included_agent_not_addon", "agent_id": id})
		}
		plan.IncludedAgentIDs = append(plan.IncludedAgentIDs, id)
	}
	return nil
}

func (s *usagePlanService) CreatePlan(ctx context.Context, plan *types.UsagePlan) (*types.UsagePlan, error) {
	if err := normalizePlan(plan); err != nil {
		return nil, err
	}
	if err := s.validateIncludedAgents(ctx, plan, nil); err != nil {
		return nil, err
	}
	plan.ID = uuid.New().String()
	plan.CreatedAt = s.now()
	plan.UpdatedAt = plan.CreatedAt
	if err := s.repo.CreatePlan(ctx, plan); err != nil {
		if isUniqueViolation(err) {
			return nil, apperrors.NewConflictError("a plan with this code already exists")
		}
		return nil, err
	}
	return plan, nil
}

func (s *usagePlanService) UpdatePlan(ctx context.Context, plan *types.UsagePlan) (*types.UsagePlan, error) {
	existing, err := s.GetPlan(ctx, plan.ID)
	if err != nil {
		return nil, err
	}
	if err := normalizePlan(plan); err != nil {
		return nil, err
	}
	// a client that does not send the field (older admin page, script)
	// keeps the plan's list; an explicit [] clears it
	if plan.IncludedAgentIDs == nil {
		plan.IncludedAgentIDs = existing.IncludedAgentIDs
	}
	if err := s.validateIncludedAgents(ctx, plan, existing.IncludedAgentIDs); err != nil {
		return nil, err
	}
	plan.CreatedAt = existing.CreatedAt
	if err := s.repo.UpdatePlan(ctx, plan); err != nil {
		if isUniqueViolation(err) {
			return nil, apperrors.NewConflictError("a plan with this code already exists")
		}
		return nil, err
	}
	return plan, nil
}

// GrantSignupPlan gives a newly created account the personal plan named by
// the setting usage.signup_plan_id, for usage.signup_plan_days days (0 = no
// end date). Nothing happens when the setting is empty, the plan is gone,
// inactive or not a personal plan, or the account already holds a package.
func (s *usagePlanService) GrantSignupPlan(ctx context.Context, userID string) (*types.UsageSubscriptionView, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || s.settings == nil {
		return nil, nil
	}
	planID := strings.TrimSpace(s.settings.GetString(ctx, types.UsageSignupPlanSettingKey, "", ""))
	if planID == "" {
		return nil, nil
	}
	plan, err := s.repo.GetPlan(ctx, planID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if plan == nil || !plan.IsActive || plan.ScopeKind != types.UsagePlanScopeUser {
		logger.Warnf(ctx, "signup plan %s is missing, inactive or not personal; no package granted", planID)
		return nil, nil
	}
	cur, err := s.repo.GetActiveSubscription(ctx, types.UsageScopeUser, userID)
	if err != nil {
		return nil, err
	}
	if cur != nil {
		return nil, nil
	}
	now := s.now()
	sub := &types.UsageSubscription{
		ScopeType: types.UsageScopeUser,
		ScopeID:   userID,
		PlanID:    plan.ID,
		Mode:      types.UsageModePool,
		StartsAt:  now,
		Status:    types.UsageSubscriptionActive,
		Note:      "Gói tặng khi đăng ký",
	}
	days := s.settings.GetInt(ctx, types.UsageSignupPlanDaysSettingKey, "", types.UsageSignupPlanDaysDefault)
	if days < 0 {
		// only 0 means "no end date": a negative value written through the
		// API must not hand out a never-expiring package
		days = types.UsageSignupPlanDaysDefault
	}
	if days > 0 {
		ends := types.EndOfDayVN(now.AddDate(0, 0, int(min(days, 3650))))
		sub.EndsAt = &ends
	}
	return s.CreateSubscription(ctx, sub)
}

func (s *usagePlanService) DeletePlan(ctx context.Context, id string) error {
	if _, err := s.GetPlan(ctx, id); err != nil {
		return err
	}
	n, err := s.repo.CountSubscriptionsByPlan(ctx, id)
	if err != nil {
		return err
	}
	if n > 0 {
		return apperrors.NewConflictError(
			fmt.Sprintf("%d subscription(s) use this plan; deactivate it instead", n))
	}
	return s.repo.DeletePlan(ctx, id)
}

func (s *usagePlanService) normalizeSubscription(ctx context.Context, sub *types.UsageSubscription) error {
	sub.ScopeType = strings.TrimSpace(sub.ScopeType)
	sub.ScopeID = strings.TrimSpace(sub.ScopeID)
	if sub.ScopeType != types.UsageScopeTenant && sub.ScopeType != types.UsageScopeUser {
		return apperrors.NewBadRequestError("scope_type must be tenant or user")
	}
	if sub.ScopeID == "" {
		return apperrors.NewBadRequestError("scope_id is required")
	}
	plan, err := s.GetPlan(ctx, sub.PlanID)
	if err != nil {
		return err
	}
	if plan.ScopeKind != sub.ScopeType {
		return apperrors.NewBadRequestError(fmt.Sprintf("plan %s is a %s plan", plan.Code, plan.ScopeKind))
	}
	if sub.Mode == "" {
		sub.Mode = plan.Mode
	}
	if sub.ScopeType == types.UsageScopeUser {
		sub.Mode = types.UsageModePool
	}
	if sub.Mode != types.UsageModePool && sub.Mode != types.UsageModeSeat {
		return apperrors.NewBadRequestError("mode must be pool or seat")
	}
	if sub.Mode == types.UsageModeSeat && sub.Seats <= 0 {
		return apperrors.NewBadRequestError("seat mode needs seats > 0")
	}
	if sub.Mode == types.UsageModePool {
		sub.Seats = 0
	}
	if sub.LimitsOverride != nil {
		if err := sub.LimitsOverride.Validate(); err != nil {
			return apperrors.NewBadRequestError(err.Error())
		}
	}
	if sub.Status == "" {
		sub.Status = types.UsageSubscriptionActive
	}
	if sub.Status != types.UsageSubscriptionActive && sub.Status != types.UsageSubscriptionCancelled {
		return apperrors.NewBadRequestError("status must be active or cancelled")
	}
	if sub.StartsAt.IsZero() {
		sub.StartsAt = s.now()
	}
	if sub.EndsAt != nil {
		// a day ends at 24:00 Vietnam time (usage_calendar.go)
		end := types.EndOfDayVN(*sub.EndsAt)
		sub.EndsAt = &end
	}
	if sub.EndsAt != nil && !sub.EndsAt.After(sub.StartsAt) {
		return apperrors.NewBadRequestError("ends_at must be after starts_at")
	}
	sub.Plan = plan
	return nil
}

func (s *usagePlanService) ListSubscriptions(
	ctx context.Context, filter types.UsageSubscriptionFilter,
) ([]*types.UsageSubscriptionView, error) {
	subs, err := s.repo.ListSubscriptions(ctx, filter)
	if err != nil {
		return nil, err
	}
	var guests []*types.User
	if s.users != nil && (filter.ScopeType == "" || filter.ScopeType == types.UsageScopeUser) {
		if guests, err = s.users.ListGuestUsers(ctx); err != nil {
			return nil, err
		}
	}
	isGuest := make(map[string]bool, len(guests))
	for _, u := range guests {
		isGuest[u.ID] = true
	}
	views := make([]*types.UsageSubscriptionView, 0, len(subs))
	for _, sub := range subs {
		scope := personalCounterScope(sub)
		if sub.ScopeType == types.UsageScopeUser && isGuest[sub.ScopeID] {
			// the guard counts every portal turn of a Guest in the guest
			// scope, whatever package they hold (a bought one too)
			scope = types.UsageScopeGuest
		}
		v, err := s.viewCounted(ctx, sub, scope)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	implicit, err := s.implicitGuestViews(ctx, filter, subs, guests)
	if err != nil {
		return nil, err
	}
	return append(views, implicit...), nil
}

// implicitGuestViews lists the guest plan of every Guest whose own package
// does not apply: no active personal subscription yet (the usage guard
// subscribes a Guest on their first question, so without these rows the
// admin page would not show the package of a Guest who has not asked
// anything), a bought one that is not current (the guard then applies the
// guest plan), or a system-admin one kept from a revoked SuperAdmin role
// (closed by the guard on the next question). Only for listings that
// could hold such a row (personal scope, active, any or the guest plan).
func (s *usagePlanService) implicitGuestViews(
	ctx context.Context, filter types.UsageSubscriptionFilter, subs []*types.UsageSubscription, guests []*types.User,
) ([]*types.UsageSubscriptionView, error) {
	if len(guests) == 0 || filter.ScopeID != "" ||
		(filter.Status != "" && filter.Status != types.UsageSubscriptionActive) ||
		(filter.PlanID != "" && filter.PlanID != types.UsageGuestPlanID) {
		return nil, nil
	}
	plan, err := s.guard.planByCode(ctx, types.UsageGuestPlanCode)
	if err != nil || plan == nil {
		return nil, err
	}
	// the listing may be filtered (guest plan only): ask for any active row.
	// A scope or status filter alone (the usage page asks for scope "user")
	// still holds every active personal row.
	active := subs
	if filter.PlanID != "" {
		if active, err = s.repo.ListSubscriptions(ctx, types.UsageSubscriptionFilter{
			ScopeType: types.UsageScopeUser, Status: types.UsageSubscriptionActive,
		}); err != nil {
			return nil, err
		}
	}
	now := s.now()
	held := map[string]bool{}
	for _, sub := range active {
		if sub.ScopeType == types.UsageScopeUser && sub.Status == types.UsageSubscriptionActive &&
			(rolePlan(sub.Plan) == types.UsageGuestPlanCode ||
				(sub.IsCurrentAt(now) && rolePlan(sub.Plan) != types.UsageSystemAdminPlanCode)) {
			held[sub.ScopeID] = true
		}
	}
	// one counters read for every Guest listed, not one per Guest
	var ids []string
	for _, u := range guests {
		if !held[u.ID] {
			ids = append(ids, u.ID)
		}
	}
	keys := types.UsagePeriodKeysAt(now)
	rows, err := s.counters.GetMany(ctx, types.UsageScopeGuest, ids, []string{keys.Day, keys.Month})
	if err != nil {
		return nil, err
	}
	rowsOf := make(map[string][]*types.UsageCounter, len(ids))
	for _, row := range rows {
		rowsOf[row.ScopeID] = append(rowsOf[row.ScopeID], row)
	}
	var out []*types.UsageSubscriptionView
	for _, u := range guests {
		if held[u.ID] {
			continue
		}
		sub := &types.UsageSubscription{
			ScopeType: types.UsageScopeUser, ScopeID: u.ID, PlanID: plan.ID, Plan: plan,
			Mode: types.UsageModePool, StartsAt: u.CreatedAt, Status: types.UsageSubscriptionActive,
		}
		statuses := limitStatusFrom(sub.EffectiveLimits(), rowsOf[u.ID], now)
		name := u.Username
		if name == "" {
			name = u.Email
		}
		out = append(out, &types.UsageSubscriptionView{
			UsageSubscription: sub, ScopeName: name, Current: true, Limits: statuses, Implicit: true,
		})
	}
	return out, nil
}

func (s *usagePlanService) GetSubscription(ctx context.Context, id string) (*types.UsageSubscriptionView, error) {
	sub, err := s.repo.GetSubscription(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NewNotFoundError("subscription not found")
	}
	if err != nil {
		return nil, err
	}
	return s.view(ctx, sub)
}

// view decorates a subscription with the scope name and the consumption
// of the counters it governs (pool: the workspace; personal: the person;
// seat mode: the workspace totals, as seats are per person).
func (s *usagePlanService) view(ctx context.Context, sub *types.UsageSubscription) (*types.UsageSubscriptionView, error) {
	return s.viewCounted(ctx, sub, personalCounterScope(sub))
}

// personalCounterScope is the counter scope a subscription's consumption is
// read from: a person's own package (guest plan, bought or sign-up) counts
// in the guest scope wherever it pays — the portal ("Cá nhân") and inside an
// organization that does not cover them (usageGuard.personalEntitlement,
// usageMeter personCounterScope); a SuperAdmin package and organization
// packages count in their own scope.
func personalCounterScope(sub *types.UsageSubscription) string {
	if sub.ScopeType == types.UsageScopeUser && rolePlan(sub.Plan) != types.UsageSystemAdminPlanCode {
		return types.UsageScopeGuest
	}
	return sub.ScopeType
}

// viewCounted is view reading the counters of counterScope.
func (s *usagePlanService) viewCounted(
	ctx context.Context, sub *types.UsageSubscription, counterScope string,
) (*types.UsageSubscriptionView, error) {
	now := s.now()
	v := &types.UsageSubscriptionView{
		UsageSubscription: sub,
		ScopeName:         s.scopeName(ctx, sub.ScopeType, sub.ScopeID),
		Current:           sub.IsCurrentAt(now),
		NotStarted: sub.Status == types.UsageSubscriptionActive && !sub.StartsAt.IsZero() &&
			now.Before(sub.StartsAt),
		Limits: []types.UsageLimitStatus{},
	}
	statuses, err := s.guard.limitStatus(ctx, sub.EffectiveLimits(), counterScope, sub.ScopeID, now)
	if err != nil {
		return nil, err
	}
	v.Limits = statuses
	if sub.Mode == types.UsageModeSeat {
		n, err := s.repo.CountSeats(ctx, sub.ID)
		if err != nil {
			return nil, err
		}
		v.SeatsUsed = n
	}
	return v, nil
}

func (s *usagePlanService) scopeName(ctx context.Context, scopeType, scopeID string) string {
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

func (s *usagePlanService) CreateSubscription(
	ctx context.Context, sub *types.UsageSubscription,
) (*types.UsageSubscriptionView, error) {
	if err := s.normalizeSubscription(ctx, sub); err != nil {
		return nil, err
	}
	if sub.Status == types.UsageSubscriptionActive {
		// Changing plan: the previous active subscription of the scope is
		// closed, its seats go with it. The guest plan is no package the
		// person chose: its row is removed rather than left as "cancelled"
		// in their history (the guard applies the guest plan without a row
		// once a bought package runs out).
		prev, err := s.repo.GetActiveSubscription(ctx, sub.ScopeType, sub.ScopeID)
		if err != nil {
			return nil, err
		}
		if prev != nil && rolePlan(prev.Plan) == types.UsageGuestPlanCode {
			if err := s.repo.DeleteSubscription(ctx, prev.ID); err != nil {
				return nil, err
			}
		} else if prev != nil {
			prev.Status = types.UsageSubscriptionCancelled
			if err := s.repo.UpdateSubscription(ctx, prev); err != nil {
				return nil, err
			}
		}
	}
	sub.ID = uuid.New().String()
	sub.CreatedAt = s.now()
	sub.UpdatedAt = sub.CreatedAt
	if err := s.repo.CreateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	return s.view(ctx, sub)
}

func (s *usagePlanService) UpdateSubscription(
	ctx context.Context, sub *types.UsageSubscription,
) (*types.UsageSubscriptionView, error) {
	existing, err := s.repo.GetSubscription(ctx, sub.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apperrors.NewNotFoundError("subscription not found")
	}
	if err != nil {
		return nil, err
	}
	// The scope never changes on update; assign a new subscription instead.
	sub.ScopeType, sub.ScopeID = existing.ScopeType, existing.ScopeID
	sub.CreatedAt = existing.CreatedAt
	if err := s.normalizeSubscription(ctx, sub); err != nil {
		return nil, err
	}
	if sub.Status == types.UsageSubscriptionActive && existing.Status != types.UsageSubscriptionActive {
		other, err := s.repo.GetActiveSubscription(ctx, sub.ScopeType, sub.ScopeID)
		if err != nil {
			return nil, err
		}
		if other != nil && other.ID != sub.ID {
			return nil, apperrors.NewConflictError("the scope already has an active subscription")
		}
	}
	if err := s.repo.UpdateSubscription(ctx, sub); err != nil {
		return nil, err
	}
	return s.view(ctx, sub)
}

func (s *usagePlanService) DeleteSubscription(ctx context.Context, id string) error {
	if _, err := s.repo.GetSubscription(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return apperrors.NewNotFoundError("subscription not found")
		}
		return err
	}
	return s.repo.DeleteSubscription(ctx, id)
}

func (s *usagePlanService) TenantOverview(ctx context.Context) ([]*types.UsageTenantOverview, error) {
	tenants, err := s.tenants.ListTenants(ctx)
	if err != nil {
		return nil, err
	}
	keys := types.UsagePeriodKeysAt(s.now())
	out := make([]*types.UsageTenantOverview, 0, len(tenants))
	for _, t := range tenants {
		if t.IsHiddenTenant() {
			continue
		}
		scopeID := types.UsageTenantScopeID(t.ID)
		row := &types.UsageTenantOverview{
			TenantID:   t.ID,
			TenantName: t.Name,
			Today:      types.UsagePeriodTotals{PeriodKey: keys.Day},
			Month:      types.UsagePeriodTotals{PeriodKey: keys.Month},
		}
		counters, err := s.counters.Get(ctx, types.UsageScopeTenant, scopeID, []string{keys.Day, keys.Month})
		if err != nil {
			return nil, err
		}
		for _, c := range counters {
			switch c.PeriodKey {
			case keys.Day:
				row.Today.AddMetric(c.Metric, c.Value)
			case keys.Month:
				row.Month.AddMetric(c.Metric, c.Value)
			}
		}
		sub, err := s.repo.GetActiveSubscription(ctx, types.UsageScopeTenant, scopeID)
		if err != nil {
			return nil, err
		}
		if sub != nil {
			v, err := s.view(ctx, sub)
			if err != nil {
				return nil, err
			}
			v.ScopeName = t.Name
			row.Subscription = v
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *usagePlanService) ListSeats(ctx context.Context, subscriptionID string) ([]*types.UsageSeat, error) {
	if _, err := s.GetSubscription(ctx, subscriptionID); err != nil {
		return nil, err
	}
	return s.repo.ListSeats(ctx, subscriptionID)
}

func (s *usagePlanService) AssignSeat(ctx context.Context, subscriptionID, userID, assignedBy string) error {
	sub, err := s.repo.GetSubscription(ctx, subscriptionID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperrors.NewNotFoundError("subscription not found")
	}
	if err != nil {
		return err
	}
	if sub.Mode != types.UsageModeSeat {
		return apperrors.NewBadRequestError("subscription is not in seat mode")
	}
	has, err := s.repo.HasSeat(ctx, subscriptionID, userID)
	if err != nil {
		return err
	}
	if has {
		return nil
	}
	n, err := s.repo.CountSeats(ctx, subscriptionID)
	if err != nil {
		return err
	}
	if n >= int64(sub.Seats) {
		return apperrors.NewConflictError(fmt.Sprintf("all %d seats are assigned", sub.Seats))
	}
	return s.repo.AddSeat(ctx, &types.UsageSeat{
		SubscriptionID: subscriptionID, UserID: userID, AssignedBy: assignedBy, AssignedAt: s.now(),
	})
}

func (s *usagePlanService) RevokeSeat(ctx context.Context, subscriptionID, userID string) error {
	return s.repo.RemoveSeat(ctx, subscriptionID, userID)
}

func (s *usagePlanService) TenantUsage(ctx context.Context, tenantID uint64) (*types.UsageTenantUsage, error) {
	out := &types.UsageTenantUsage{Enforced: s.guard.Enforced(ctx), Seats: []*types.UsageSeat{},
		Addons: []*types.UsageSubscriptionAddon{}, EndedAddons: []*types.UsageSubscriptionAddon{}}
	sub, err := s.repo.GetActiveSubscription(ctx, types.UsageScopeTenant, types.UsageTenantScopeID(tenantID))
	if err != nil {
		return nil, err
	}
	if sub == nil {
		return out, nil
	}
	v, err := s.view(ctx, sub)
	if err != nil {
		return nil, err
	}
	out.Subscription = v
	now := s.now()
	rights, err := loadAgentRights(ctx, s.repo, sub, now)
	if err != nil {
		return nil, err
	}
	for _, a := range rights.Held {
		if a.EndsAt == nil && !a.Included {
			a.EndsAt = sub.EndsAt // shown as "ends with the subscription"
		}
	}
	out.Addons = rights.Rows()
	for _, a := range rights.Ended {
		// ended lately while the subscription still runs: the admin may
		// want it back
		if a.EndsAt != nil && now.Sub(*a.EndsAt) <= types.UsageAddonEndedNoticeDays*24*time.Hour &&
			(sub.EndsAt == nil || sub.EndsAt.After(*a.EndsAt)) {
			out.EndedAddons = append(out.EndedAddons, a)
		}
	}
	if sub.Mode == types.UsageModeSeat {
		seats, err := s.repo.ListSeats(ctx, sub.ID)
		if err != nil {
			return nil, err
		}
		out.Seats = seats
	}
	return out, nil
}

// tenantSeatSubscription returns the workspace's current seat-mode
// subscription or the error the Tenant Admin should see.
func (s *usagePlanService) tenantSeatSubscription(ctx context.Context, tenantID uint64) (*types.UsageSubscription, error) {
	sub, err := s.repo.GetActiveSubscription(ctx, types.UsageScopeTenant, types.UsageTenantScopeID(tenantID))
	if err != nil {
		return nil, err
	}
	if sub == nil {
		return nil, apperrors.NewNotFoundError("the organization has no usage package")
	}
	if sub.Mode != types.UsageModeSeat {
		return nil, apperrors.NewBadRequestError("the organization package is not in seat mode")
	}
	return sub, nil
}

func (s *usagePlanService) AssignTenantSeat(ctx context.Context, tenantID uint64, userID, assignedBy string) error {
	sub, err := s.tenantSeatSubscription(ctx, tenantID)
	if err != nil {
		return err
	}
	if s.members != nil {
		m, err := s.members.Get(ctx, userID, tenantID)
		if err != nil || m == nil || m.Status != types.TenantMemberStatusActive {
			return apperrors.NewBadRequestError("the account is not an active member of the organization")
		}
	}
	return s.AssignSeat(ctx, sub.ID, userID, assignedBy)
}

func (s *usagePlanService) RevokeTenantSeat(ctx context.Context, tenantID uint64, userID string) error {
	sub, err := s.tenantSeatSubscription(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.repo.RemoveSeat(ctx, sub.ID, userID)
}

func (s *usagePlanService) ListSubscriptionAddons(
	ctx context.Context, subscriptionID string,
) ([]*types.UsageSubscriptionAddon, error) {
	if _, err := s.repo.GetSubscription(ctx, subscriptionID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("subscription not found")
		}
		return nil, err
	}
	return s.repo.ListSubscriptionAddons(ctx, subscriptionID)
}

// GrantSubscriptionAddon gives a subscription the right to use one
// specialist agent, or extends an existing grant (never shortens it; price and grantor are replaced).
// Only an "addon" agent can be granted: a basic one is already everyone's
// and an internal one follows its "Tổ chức áp dụng" list.
func (s *usagePlanService) GrantSubscriptionAddon(
	ctx context.Context, subscriptionID string, grant types.UsageSubscriptionAddonGrant, grantedBy string,
) (*types.UsageSubscriptionAddon, error) {
	if _, err := s.repo.GetSubscription(ctx, subscriptionID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("subscription not found")
		}
		return nil, err
	}
	agentID := strings.TrimSpace(grant.AgentID)
	if agentID == "" {
		return nil, apperrors.NewBadRequestError("agent_id is required")
	}
	distribution, found, err := s.repo.CustomAgentDistribution(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, apperrors.NewNotFoundError("agent not found")
	}
	if distribution != types.AgentDistributionAddon {
		return nil, apperrors.NewBadRequestError(
			"chỉ cấp quyền dùng cho trợ lý có cách phân phối Chuyên ngành (addon)")
	}
	if grant.PriceVND < 0 {
		return nil, apperrors.NewBadRequestError("price_vnd must be >= 0")
	}
	addon := &types.UsageSubscriptionAddon{
		SubscriptionID: subscriptionID,
		AgentID:        agentID,
		StartsAt:       s.now(),
		EndsAt:         grant.EndsAt,
		PriceVND:       grant.PriceVND,
		GrantedBy:      grantedBy,
	}
	if grant.StartsAt != nil && !grant.StartsAt.IsZero() {
		addon.StartsAt = *grant.StartsAt
	}
	if addon.EndsAt != nil {
		end := types.EndOfDayVN(*addon.EndsAt)
		addon.EndsAt = &end
	}
	if addon.EndsAt != nil && !addon.EndsAt.After(addon.StartsAt) {
		return nil, apperrors.NewBadRequestError("ends_at must be after starts_at")
	}
	if err := s.repo.UpsertSubscriptionAddon(ctx, addon); err != nil {
		return nil, err
	}
	return addon, nil
}

// RevokeSubscriptionAddon takes an add-on back: the agent disappears from
// the subscription holders' lists and their next turn with it gets 2104.
func (s *usagePlanService) RevokeSubscriptionAddon(ctx context.Context, subscriptionID, agentID string) error {
	deleted, err := s.repo.DeleteSubscriptionAddon(ctx, subscriptionID, strings.TrimSpace(agentID))
	if err != nil {
		return err
	}
	if !deleted {
		return apperrors.NewNotFoundError("add-on not found")
	}
	return nil
}

// includedPlanAgents names the basic agents every plan includes as users
// see them: the configuration profile's stored row when there is one (a
// SuperAdmin may have renamed it), localised like the agent picker, and
// leaving out one that is switched off. A read failure falls back to
// builtin_agents.yaml.
func includedPlanAgents(ctx context.Context, repo interfaces.UsagePlanRepository) []types.UsagePlanAgent {
	stored := map[string]*types.CustomAgent{}
	if repo != nil {
		rows, err := repo.ProfileBuiltinAgents(ctx, types.UsageIncludedAgentIDs)
		if err != nil {
			logger.Warnf(ctx, "usage: included agents read from the profile failed: %v", err)
		}
		for _, r := range rows {
			if _, ok := stored[r.ID]; !ok {
				stored[r.ID] = r
			}
		}
	}
	out := make([]types.UsagePlanAgent, 0, len(types.UsageIncludedAgentIDs))
	for _, id := range types.UsageIncludedAgentIDs {
		a := stored[id]
		if a != nil {
			types.ApplyBuiltinAgentLocalization(ctx, a)
		} else {
			a = types.GetBuiltinAgentWithContext(ctx, id, 0)
		}
		if a == nil || !a.EffectiveEnabled() {
			continue
		}
		out = append(out, types.UsagePlanAgent{ID: id, Name: a.Name})
	}
	return out
}

func (s *usagePlanService) ListAgentAddons(ctx context.Context, includeInactive bool) (*types.UsageAgentAddonCatalogue, error) {
	rows, err := s.repo.ListAgentAddons(ctx, includeInactive)
	if err != nil {
		return nil, err
	}
	addonAgents, err := s.repo.LiveAddonAgents(ctx)
	if err != nil {
		return nil, err
	}
	return &types.UsageAgentAddonCatalogue{
		Addons: rows, IncludedAgents: includedPlanAgents(ctx, s.repo), AddonAgents: addonAgents,
	}, nil
}

// planOwnAgents names the specialist agents plan includes, in the plan's
// order, flagged Included; ids that are no longer live addon agents (live =
// LiveAddonAgents) are left out — they grant nothing either.
func planOwnAgents(plan *types.UsagePlan, live []types.UsagePlanAgent) []types.UsagePlanAgent {
	out := []types.UsagePlanAgent{}
	if plan == nil || len(plan.IncludedAgentIDs) == 0 {
		return out
	}
	names := make(map[string]string, len(live))
	for _, a := range live {
		names[a.ID] = a.Name
	}
	for _, id := range plan.IncludedAgentIDs {
		if name, ok := names[id]; ok {
			out = append(out, types.UsagePlanAgent{ID: id, Name: name, Included: true})
		}
	}
	return out
}

// agentRights is what a subscription gives in specialist agents at one
// instant: the add-ons it bought and the agents its plan includes
// (usage_plans.included_agent_ids). The one place inclusion is merged with
// purchases for the organization's usage view, the buy page and the
// "buy it again" banner.
type agentRights struct {
	// Plan is the subscription's plan (nil when it is gone).
	Plan *types.UsagePlan
	// Held are the current bought rows; one for an agent the plan also
	// includes is flagged Included (its stored end is kept: renewal pricing
	// reads it).
	Held []*types.UsageSubscriptionAddon
	// Included are the live agents the plan includes that are not bought,
	// only while the subscription is current.
	Included []types.UsagePlanAgent
	// Ended are bought rows no longer current (ends_at passed), never for
	// an agent the plan includes: nothing to buy again.
	Ended []*types.UsageSubscriptionAddon
	sub   *types.UsageSubscription
}

// loadAgentRights reads the rights of sub at now. The plan is the preloaded
// sub.Plan, else read by id (a missing plan includes nothing).
func loadAgentRights(
	ctx context.Context, repo interfaces.UsagePlanRepository, sub *types.UsageSubscription, now time.Time,
) (*agentRights, error) {
	out := &agentRights{Held: []*types.UsageSubscriptionAddon{}, Included: []types.UsagePlanAgent{},
		Ended: []*types.UsageSubscriptionAddon{}, sub: sub}
	if sub == nil {
		return out, nil
	}
	out.Plan = sub.Plan
	if out.Plan == nil {
		plan, err := repo.GetPlan(ctx, sub.PlanID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		out.Plan = plan
	}
	var included []types.UsagePlanAgent
	if sub.IsCurrentAt(now) && out.Plan != nil && len(out.Plan.IncludedAgentIDs) > 0 {
		live, err := repo.LiveAddonAgents(ctx)
		if err != nil {
			return nil, err
		}
		included = planOwnAgents(out.Plan, live)
	}
	isIncluded := make(map[string]bool, len(included))
	for _, a := range included {
		isIncluded[a.ID] = true
	}
	rows, err := repo.ListSubscriptionAddons(ctx, sub.ID)
	if err != nil {
		return nil, err
	}
	bought := map[string]bool{}
	for _, a := range rows {
		switch {
		case a.IsCurrentAt(now):
			a.Included = isIncluded[a.AgentID]
			bought[a.AgentID] = true
			out.Held = append(out.Held, a)
		case a.EndsAt != nil && !a.EndsAt.After(now) && !isIncluded[a.AgentID]:
			out.Ended = append(out.Ended, a)
		}
	}
	for _, a := range included {
		if !bought[a.ID] {
			out.Included = append(out.Included, a)
		}
	}
	return out, nil
}

// Rows lists every agent right once: the bought rows, then a synthesized
// Included row (no end of its own) per plan-included agent not bought.
func (r *agentRights) Rows() []*types.UsageSubscriptionAddon {
	out := append([]*types.UsageSubscriptionAddon{}, r.Held...)
	for _, a := range r.Included {
		row := &types.UsageSubscriptionAddon{AgentID: a.ID, AgentName: a.Name, Included: true}
		if r.sub != nil {
			row.SubscriptionID, row.StartsAt = r.sub.ID, r.sub.StartsAt
		}
		out = append(out, row)
	}
	return out
}

// validateAgentAddon normalizes a catalogue row and checks it: an addon
// agent, a price >= 0, plans that exist.
func (s *usagePlanService) validateAgentAddon(ctx context.Context, row *types.UsageAgentAddon) error {
	row.AgentID = strings.TrimSpace(row.AgentID)
	row.Description = strings.TrimSpace(row.Description)
	row.PlanIDs = row.PlanIDs.Normalized()
	if row.AgentID == "" {
		return apperrors.NewBadRequestError("agent_id is required")
	}
	if row.PriceVND < 0 {
		return apperrors.NewBadRequestError("price_vnd must be >= 0")
	}
	distribution, found, err := s.repo.CustomAgentDistribution(ctx, row.AgentID)
	if err != nil {
		return err
	}
	if !found {
		return apperrors.NewNotFoundError("agent not found")
	}
	if distribution != types.AgentDistributionAddon {
		return apperrors.NewBadRequestError(
			"chỉ trợ lý có cách phân phối Chuyên ngành (addon) mới bán kèm gói dịch vụ được")
	}
	for _, id := range row.PlanIDs {
		if _, err := s.repo.GetPlan(ctx, id); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewBadRequestError(fmt.Sprintf("plan %q does not exist", id))
			}
			return err
		}
	}
	return nil
}

func (s *usagePlanService) CreateAgentAddon(ctx context.Context, row *types.UsageAgentAddon) (*types.UsageAgentAddon, error) {
	if err := s.validateAgentAddon(ctx, row); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetAgentAddon(ctx, row.AgentID); err == nil {
		return nil, apperrors.NewConflictError("this agent is already in the add-on catalogue")
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err := s.repo.CreateAgentAddon(ctx, row); err != nil {
		return nil, err
	}
	return s.repo.GetAgentAddon(ctx, row.AgentID)
}

func (s *usagePlanService) UpdateAgentAddon(ctx context.Context, row *types.UsageAgentAddon) (*types.UsageAgentAddon, error) {
	if _, err := s.repo.GetAgentAddon(ctx, strings.TrimSpace(row.AgentID)); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("add-on not found")
		}
		return nil, err
	}
	if err := s.validateAgentAddon(ctx, row); err != nil {
		return nil, err
	}
	if err := s.repo.UpdateAgentAddon(ctx, row); err != nil {
		return nil, err
	}
	return s.repo.GetAgentAddon(ctx, row.AgentID)
}

// DeleteAgentAddon takes an agent out of the catalogue. Subscriptions that
// already hold it keep their rights until they end (usage_subscription_addons
// is untouched).
func (s *usagePlanService) DeleteAgentAddon(ctx context.Context, agentID string) error {
	deleted, err := s.repo.DeleteAgentAddon(ctx, strings.TrimSpace(agentID))
	if err != nil {
		return err
	}
	if !deleted {
		return apperrors.NewNotFoundError("add-on not found")
	}
	return nil
}
