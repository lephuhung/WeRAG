package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// Refunds of paid orders (types/usage_refund.go for the policy and the
// states). Which orders a refund can be computed for, and how:
//
//   - A paid, not refunded plan order (kind "plan": a fresh plan, a renewal
//     or a plan change) whose package is still active and whose time has
//     not run out. An order paid before orders recorded the time they
//     bought (no PeriodStartsAt) is refused: a SuperAdmin handles it.
//   - The newest plan order of a package is refunded first (a later plan
//     order refuses). Add-on and seat orders paid on the package after it
//     are refunded with it (asking for one of them alone is refused): ending
//     the package ends what they bought. Those bought before the order's own
//     time started (on a renewal paid ahead) cannot be split and are sent to
//     manual handling.
//   - Paid = what the order transferred (TotalVND, after promo codes) + the
//     plan-change credit it used (CreditVND: money paid earlier) + what the
//     add-on / seat orders refunded with it paid − what a renewal paid for
//     the period before its own months (KeptVND: seats added then, add-on
//     time up to that end — used then or in use now).
//   - Tokens included = the package's token limit (its override, else the
//     plan's; a month limit, else a day limit) × the months (or calendar
//     days) the order bought × its seats in seat mode, + each seat order's
//     seats for its own time. No token limit (unlimited, questions only) =
//     refused: there is nothing to prorate.
//   - Tokens used = the "tokens" day counters the usage guard charges the
//     package to (the Tổ chức's for an organization package; the person's
//     "user" and, for public-portal turns, "guest" counters for a personal
//     one) over the order's own time, from its start to now. A day counts
//     whole (the first day includes what was used before the purchase).
//   - Amount = floor(paid × (included − min(used, included)) ÷ included).
//   - Approval marks the orders refunded (usage_orders.refunded_at: credit
//     and later refunds skip them). An order whose time has started cancels
//     the package now (seats and add-ons go with it); a renewal paid ahead
//     moves the package end back to where the earlier orders paid it to and
//     cuts add-on time beyond it; seats stay until then.
//   - Telegram and the audit log never carry reasons, messages or bank
//     details; the access log keeps no refund bodies; payout details are
//     cleared UsageRefundPayoutRetentionDays after the refund closed.

// usageRefundService implements interfaces.UsageRefundService.
type usageRefundService struct {
	repo          interfaces.UsageRefundRepository
	orders        interfaces.UsageBillingRepository
	planRepo      interfaces.UsagePlanRepository
	plans         interfaces.UsagePlanService
	users         interfaces.UserRepository
	members       interfaces.TenantMemberRepository
	tenants       interfaces.TenantRepository
	notifications interfaces.UserNotificationRepository
	audit         interfaces.AuditLogService
	alerts        *TelegramAlerts
	expiry        *PackageExpiryNotifier
	// referrals takes back the referral reward earned on refunded orders
	// (nil = none).
	referrals interfaces.ReferralLedger
	now       func() time.Time
}

// NewUsageRefundService creates the service.
func NewUsageRefundService(
	repo interfaces.UsageRefundRepository,
	orders interfaces.UsageBillingRepository,
	planRepo interfaces.UsagePlanRepository,
	plans interfaces.UsagePlanService,
	users interfaces.UserRepository,
	members interfaces.TenantMemberRepository,
	tenants interfaces.TenantRepository,
	notifications interfaces.UserNotificationRepository,
	audit interfaces.AuditLogService,
	alerts *TelegramAlerts,
	expiry *PackageExpiryNotifier,
	referrals interfaces.ReferralLedger,
) interfaces.UsageRefundService {
	return &usageRefundService{
		repo: repo, orders: orders, planRepo: planRepo, plans: plans, users: users, members: members,
		tenants: tenants, notifications: notifications, audit: audit, alerts: alerts, expiry: expiry,
		referrals: referrals, now: time.Now,
	}
}

// refundRefusal is why a refund cannot be computed.
type refundRefusal struct {
	reason, message string
	details         map[string]any
}

func (r *refundRefusal) err() error {
	d := map[string]any{"reason": r.reason}
	for k, v := range r.details {
		d[k] = v
	}
	return apperrors.NewConflictError(r.message).WithDetails(d)
}

// ---- access ------------------------------------------------------------------

// ownsScope: the person for a personal package, an admin of the Tổ chức
// (working in it now) for an organization package.
func ownsScope(a types.UsageRefundActor, scopeType, scopeID string) bool {
	switch scopeType {
	case types.UsageScopeUser:
		return a.UserID != "" && a.UserID == scopeID
	case types.UsageScopeTenant:
		return a.TenantAdmin && a.TenantID != 0 && strconv.FormatUint(a.TenantID, 10) == scopeID
	}
	return false
}

func canSeeRefundScope(a types.UsageRefundActor, scopeType, scopeID string) bool {
	return a.SuperAdmin || ownsScope(a, scopeType, scopeID)
}

func refundNotFound() error { return apperrors.NewNotFoundError("refund not found") }

func requireSuperAdmin(a types.UsageRefundActor) error {
	if !a.SuperAdmin {
		return apperrors.NewForbiddenError("only a SuperAdmin can do this")
	}
	return nil
}

// ---- computation -------------------------------------------------------------

// tokenQuota picks the token limit of limits: per month, else per day
// (0 = none: no limit, or unlimited).
func tokenQuota(limits types.UsageLimits) (limit int64, period string) {
	var day int64
	for _, l := range limits {
		if l.Metric != types.UsageMetricTokens || l.Limit <= 0 {
			continue
		}
		switch l.Period {
		case types.UsagePeriodMonth:
			if limit == 0 || l.Limit < limit {
				limit = l.Limit
			}
		case types.UsagePeriodDay:
			if day == 0 || l.Limit < day {
				day = l.Limit
			}
		}
	}
	if limit > 0 {
		return limit, types.UsagePeriodMonth
	}
	if day > 0 {
		return day, types.UsagePeriodDay
	}
	return 0, ""
}

// proRataRefund = floor(paid × (included − min(used, included)) / included),
// 0 when nothing is included; big integers (paid × tokens overflows int64).
func proRataRefund(paid, included, used int64) (amount int64, ratio float64) {
	if paid <= 0 || included <= 0 {
		return 0, 1
	}
	if used < 0 {
		used = 0
	}
	if used > included {
		used = included
	}
	n := new(big.Int).Mul(big.NewInt(paid), big.NewInt(included-used))
	n.Quo(n, big.NewInt(included))
	return n.Int64(), float64(used) / float64(included)
}

// orderPeriod is the time the order bought; ok is false for an order paid
// before orders recorded it (no PeriodStartsAt / ResultEndsAt).
func orderPeriod(o *types.UsageOrder) (start, end time.Time, ok bool) {
	if o.PeriodStartsAt == nil || o.ResultEndsAt == nil {
		return time.Time{}, time.Time{}, false
	}
	return *o.PeriodStartsAt, *o.ResultEndsAt, o.ResultEndsAt.After(*o.PeriodStartsAt)
}

// refundCounterScopes are the counter scopes the usage guard charges a
// package's turns to: the Tổ chức's for an organization package; for a
// personal one the person's "guest" counters (turns in the public portal
// and those it pays inside an organization that does not cover them, see
// personCounterScope) and their "user" counters (a SuperAdmin package, and
// turns counted before personal packages moved to the guest scope).
func refundCounterScopes(scopeType string) []string {
	if scopeType == types.UsageScopeTenant {
		return []string{types.UsageScopeTenant}
	}
	return []string{types.UsageScopeUser, types.UsageScopeGuest}
}

// renewalCurrentPart is the list price of what a renewal order paid for the
// current period rather than for its own months: the seats it added from
// now to the current end (ProrationVND) and, on its add-on lines, the gap
// to the current end and the added seats of rights already held. That part
// is in use and stays when the renewal is refunded.
func renewalCurrentPart(o *types.UsageOrder) int64 {
	part := o.ProrationVND
	for _, l := range o.Addons {
		part += l.GapVND + l.ExtraUnitsVND
	}
	return part
}

// seatOrderTokens is the token quota a seat order added: its seats for
// its own time, a month limit prorated by the calendar days of that time
// against the plan order's days and months.
func seatOrderTokens(x *types.UsageOrder, limit int64, period string, planStart, planEnd time.Time, planMonths int) (int64, bool) {
	xs, xe, ok := orderPeriod(x)
	if !ok {
		return 0, false
	}
	seats := int64(max(x.Seats, 0))
	days := int64(types.CalendarDaysVN(xs, xe))
	if period == types.UsagePeriodDay {
		return limit * seats * days, true
	}
	planDays := int64(types.CalendarDaysVN(planStart, planEnd))
	if planDays <= 0 {
		return 0, true
	}
	n := new(big.Int).Mul(big.NewInt(limit*seats), big.NewInt(days*int64(max(planMonths, 1))))
	n.Quo(n, big.NewInt(planDays))
	return n.Int64(), true
}

// compute works out the refund of o now (nil refusal = eligible).
func (s *usageRefundService) compute(ctx context.Context, o *types.UsageOrder) (*types.UsageRefundBreakdown, *refundRefusal, error) {
	now := s.now()
	if o.Status != types.UsageOrderPaid {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNotPaid, message: "chỉ hoàn tiền được đơn đã thanh toán"}, nil
	}
	if o.RefundedAt != nil {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedAlreadyPaid, message: "đơn này đã được duyệt hoàn tiền"}, nil
	}
	if o.Kind != "" && o.Kind != types.UsageOrderKindPlan {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedKind,
			message: "đơn mua thêm chỗ hoặc trợ lý chuyên ngành được hoàn cùng đơn gói của nó; hãy yêu cầu hoàn tiền đơn gói"}, nil
	}
	if o.TotalVND+o.CreditVND <= 0 {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNothingPaid, message: "đơn không có số tiền đã trả để hoàn"}, nil
	}
	done, err := s.repo.PaidForOrder(ctx, o.ID)
	if err != nil {
		return nil, nil, err
	}
	if done {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedAlreadyPaid, message: "đơn này đã được duyệt hoàn tiền"}, nil
	}
	start, end, ok := orderPeriod(o)
	if !ok {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedLegacy,
			message: "đơn cũ không ghi thời gian đã mua nên hệ thống không tự tính được; SuperAdmin xử lý thủ công"}, nil
	}
	noSub := &refundRefusal{reason: types.UsageRefundRefusedNoSub, message: "gói của đơn không còn hiệu lực"}
	if o.SubscriptionID == nil || *o.SubscriptionID == "" {
		return nil, noSub, nil
	}
	sub, err := s.planRepo.GetSubscription(ctx, *o.SubscriptionID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, noSub, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !sub.IsCurrentAt(now) {
		return nil, noSub, nil
	}
	if !end.After(now) {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedPeriodOver, message: "thời gian đơn đã mua đã hết"}, nil
	}
	rewind := now.Before(start)
	// the newest plan order of the package is refunded first; add-on and
	// seat orders paid after it go with it (ending the package ends them)
	others, err := s.repo.PaidOrdersOfSubscription(ctx, sub.ID)
	if err != nil {
		return nil, nil, err
	}
	var laterPlans, dependentCodes []string
	var dependents []*types.UsageOrder
	for _, x := range others {
		if x.ID == o.ID || !paidAfter(x, o) {
			continue
		}
		if x.Kind == types.UsageOrderKindAddon || x.Kind == types.UsageOrderKindSeats {
			dependents = append(dependents, x)
			dependentCodes = append(dependentCodes, x.OrderCode)
			continue
		}
		laterPlans = append(laterPlans, x.OrderCode)
	}
	if len(laterPlans) > 0 {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedLaterOrder,
			message: "gói còn đơn gói thanh toán sau đơn này (" + strings.Join(laterPlans, ", ") + "); hãy hoàn đơn mới nhất trước",
			details: map[string]any{"order_codes": laterPlans}}, nil
	}
	// add-ons and seats bought before the order's own time started (on a
	// renewal paid ahead) were priced across the current period and the
	// renewed one: they cannot be split at the renewal's ratio
	var manual []string
	for _, x := range dependents {
		if rewind || paidAt(x).Before(start) {
			manual = append(manual, x.OrderCode)
		}
	}
	if len(manual) > 0 {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedManual,
			message: "gói có đơn mua thêm (" + strings.Join(manual, ", ") + ") trước khi đơn gia hạn bắt đầu; SuperAdmin xử lý thủ công",
			details: map[string]any{"order_codes": manual}}, nil
	}
	limit, period := tokenQuota(sub.EffectiveLimits())
	if limit <= 0 {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNoQuota,
			message: "gói không có hạn mức token (không giới hạn hoặc tính theo câu hỏi) nên hệ thống không tự tính được số tiền hoàn"}, nil
	}
	units := int64(1)
	if sub.Mode == types.UsageModeSeat {
		units = int64(max(o.Seats, 1))
	}
	periods := int64(max(o.Months, 1))
	if period == types.UsagePeriodDay {
		periods = int64(types.CalendarDaysVN(start, end))
	}
	b := &types.UsageRefundBreakdown{
		OrderID: o.ID, OrderCode: o.OrderCode, PlanName: o.PlanName,
		PaidVND: o.TotalVND + o.CreditVND, TotalVND: o.TotalVND, CreditVND: o.CreditVND,
		LimitTokens: limit, LimitPeriod: period, Periods: periods, Units: units,
		IncludedTokens: limit * periods * units,
		PeriodStartsAt: start, PeriodEndsAt: end, SubscriptionID: sub.ID,
		InvoiceIssued: o.InvoiceIssuedAt != nil, ComputedAt: now,
	}
	b.CountedScope, b.CountedScopeID = o.ScopeType, o.ScopeID
	b.CountedScopes = refundCounterScopes(o.ScopeType)
	for _, x := range dependents {
		d := types.UsageRefundDependent{OrderID: x.ID, OrderCode: x.OrderCode, Kind: x.Kind, PaidVND: x.TotalVND + x.CreditVND}
		if x.Kind == types.UsageOrderKindSeats {
			tokens, ok := seatOrderTokens(x, limit, period, start, end, o.Months)
			if !ok {
				return nil, &refundRefusal{reason: types.UsageRefundRefusedLegacy,
					message: "đơn mua thêm chỗ " + x.OrderCode + " không ghi thời gian đã mua; SuperAdmin xử lý thủ công"}, nil
			}
			d.IncludedTokens = tokens
			b.IncludedTokens += tokens
		}
		b.Dependents = append(b.Dependents, d)
		b.DependentsVND += d.PaidVND
		b.PaidVND += d.PaidVND
		if x.InvoiceIssuedAt != nil {
			b.InvoiceIssued = true
		}
	}
	// what a renewal paid for the period before its own months (seats added
	// then, add-on time up to that end) was used then, or is in use now:
	// never refunded, whether the renewal has started or not
	b.KeptVND = min(netPaid(o, renewalCurrentPart(o)), b.PaidVND)
	b.PaidVND -= b.KeptVND
	if b.PaidVND <= 0 {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNothingPaid, message: "đơn không có số tiền đã trả để hoàn"}, nil
	}
	if rewind {
		// a renewal paid ahead: nothing of its own months used yet
		b.EndMode = types.UsageRefundEndRewind
		back := start
		b.RewindTo = &back
		b.UsedUntil = start
	} else {
		b.EndMode = types.UsageRefundEndNow
		b.UsedUntil = now
		from := types.UsagePeriodKeysAt(start).Day
		to := types.UsagePeriodKeysAt(b.UsedUntil.Add(-time.Nanosecond)).Day
		used, err := s.repo.SumDayTokens(ctx, b.CountedScopes, b.CountedScopeID, from, to)
		if err != nil {
			return nil, nil, err
		}
		b.UsedTokens = used
	}
	b.AmountVND, b.UsedRatio = proRataRefund(b.PaidVND, b.IncludedTokens, b.UsedTokens)
	return b, nil, nil
}

// paidAfter reports whether x was paid after o.
func paidAfter(x, o *types.UsageOrder) bool {
	switch {
	case x.PaidAt != nil && o.PaidAt != nil:
		return x.PaidAt.After(*o.PaidAt)
	default:
		return x.CreatedAt.After(o.CreatedAt)
	}
}

// ---- reads ---------------------------------------------------------------------

func (s *usageRefundService) orderFor(ctx context.Context, a types.UsageRefundActor, id, code string) (*types.UsageOrder, error) {
	var o *types.UsageOrder
	var err error
	if code != "" {
		o, err = s.orders.GetOrderByCode(ctx, strings.ToUpper(strings.TrimSpace(code)))
	} else {
		o, err = s.orders.GetOrder(ctx, id)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !canSeeRefundScope(a, o.ScopeType, o.ScopeID)) {
		return nil, apperrors.NewNotFoundError("order not found")
	}
	return o, err
}

func (s *usageRefundService) Quote(ctx context.Context, a types.UsageRefundActor, orderID string) (*types.UsageRefundQuote, error) {
	o, err := s.orderFor(ctx, a, orderID, "")
	if err != nil {
		return nil, err
	}
	return s.quote(ctx, o)
}

func (s *usageRefundService) QuoteByCode(ctx context.Context, a types.UsageRefundActor, code string) (*types.UsageRefundQuote, error) {
	o, err := s.orderFor(ctx, a, "", code)
	if err != nil {
		return nil, err
	}
	return s.quote(ctx, o)
}

func (s *usageRefundService) quote(ctx context.Context, o *types.UsageOrder) (*types.UsageRefundQuote, error) {
	q := &types.UsageRefundQuote{}
	open, err := s.repo.OpenForOrder(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	q.Open = open
	b, refusal, err := s.compute(ctx, o)
	if err != nil {
		return nil, err
	}
	if refusal != nil {
		q.Reason, q.Message = refusal.reason, refusal.message
		return q, nil
	}
	q.Breakdown = b
	q.Eligible = open == nil
	if open != nil {
		q.Reason, q.Message = types.UsageRefundRefusedOpen, "đơn đang có yêu cầu hoàn tiền "+open.RefundCode
	}
	return q, nil
}

func (s *usageRefundService) Get(ctx context.Context, a types.UsageRefundActor, id string) (*types.UsageRefundView, error) {
	r, err := s.repo.Get(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !canSeeRefundScope(a, r.ScopeType, r.ScopeID)) {
		return nil, refundNotFound()
	}
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, a, r)
}

func (s *usageRefundService) ListForScope(
	ctx context.Context, a types.UsageRefundActor, scopeType, scopeID string,
) ([]*types.UsageRefundView, error) {
	if !canSeeRefundScope(a, scopeType, scopeID) {
		return []*types.UsageRefundView{}, nil
	}
	rows, err := s.repo.List(ctx, types.UsageRefundFilter{ScopeType: scopeType, ScopeID: scopeID, Limit: 100})
	if err != nil {
		return nil, err
	}
	return s.views(ctx, a, rows, true)
}

func (s *usageRefundService) List(ctx context.Context, a types.UsageRefundActor, f types.UsageRefundFilter) ([]*types.UsageRefundView, error) {
	if err := requireSuperAdmin(a); err != nil {
		return nil, err
	}
	rows, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, err
	}
	return s.views(ctx, a, rows, false)
}

func (s *usageRefundService) Summary(ctx context.Context, a types.UsageRefundActor) (*types.UsageRefundSummary, error) {
	if err := requireSuperAdmin(a); err != nil {
		return nil, err
	}
	return s.repo.Summary(ctx)
}

func (s *usageRefundService) views(
	ctx context.Context, a types.UsageRefundActor, rows []*types.UsageRefund, withMessages bool,
) ([]*types.UsageRefundView, error) {
	out := make([]*types.UsageRefundView, 0, len(rows))
	for _, r := range rows {
		if withMessages {
			v, err := s.detail(ctx, a, r)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
			continue
		}
		out = append(out, s.view(ctx, a, r))
	}
	return out, nil
}

func (s *usageRefundService) view(ctx context.Context, a types.UsageRefundActor, r *types.UsageRefund) *types.UsageRefundView {
	v := &types.UsageRefundView{UsageRefund: r, ScopeName: s.scopeName(ctx, r.ScopeType, r.ScopeID)}
	if r.PayoutSetBy != "" {
		v.PayoutSetByName = s.userName(ctx, r.PayoutSetBy)
	}
	if r.Status == types.UsageRefundAwaitingPayoutInfo && r.DecidedAt != nil {
		v.HeldDays = int(s.now().Sub(*r.DecidedAt).Hours() / 24)
	}
	if !a.SuperAdmin {
		// who decided is the SuperAdmins' business
		cp := *r
		cp.DecidedBy, cp.PaidBy, cp.CancelledBy = "", "", ""
		v.UsageRefund = &cp
	}
	return v
}

func (s *usageRefundService) detail(ctx context.Context, a types.UsageRefundActor, r *types.UsageRefund) (*types.UsageRefundView, error) {
	v := s.view(ctx, a, r)
	msgs, err := s.repo.ListMessages(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.AuthorID)
	}
	names := map[string]*types.User{}
	if len(ids) > 0 && s.users != nil {
		if got, err := s.users.GetUsersByIDs(ctx, ids); err == nil {
			names = got
		}
	}
	for _, m := range msgs {
		switch {
		case m.AuthorRole == types.UsageRefundAuthorAdmin && !a.SuperAdmin:
			// the buyer side sees "Quản trị hệ thống", not who
			m.AuthorName = "Quản trị hệ thống"
			m.AuthorID = ""
		case names[m.AuthorID] != nil:
			m.AuthorName = userLabel(names[m.AuthorID])
		}
	}
	v.Messages = msgs
	return v, nil
}

func userLabel(u *types.User) string {
	if u == nil {
		return ""
	}
	if u.Username != "" {
		return u.Username
	}
	return u.Email
}

func (s *usageRefundService) scopeName(ctx context.Context, scopeType, scopeID string) string {
	switch scopeType {
	case types.UsageScopeTenant:
		if id, ok := parseTenantScope(scopeID); ok && s.tenants != nil {
			if t, err := s.tenants.GetTenantByID(ctx, id); err == nil && t != nil {
				return t.Name
			}
		}
	case types.UsageScopeUser:
		if s.users != nil {
			if u, err := s.users.GetUserByID(ctx, scopeID); err == nil && u != nil {
				return userLabel(u)
			}
		}
	}
	return scopeID
}

// ---- transitions -----------------------------------------------------------------

func newRefundCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	var sb strings.Builder
	sb.WriteString("HT")
	for _, x := range b {
		sb.WriteByte(usageOrderCodeAlphabet[int(x)%len(usageOrderCodeAlphabet)])
	}
	return sb.String(), nil
}

func cleanText(s string, maxRunes int, field string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
	if utf8.RuneCountInString(s) > maxRunes {
		return "", apperrors.NewBadRequestError(fmt.Sprintf("%s must be at most %d characters", field, maxRunes))
	}
	return s, nil
}

func (s *usageRefundService) RequestByCode(
	ctx context.Context, a types.UsageRefundActor, code string, req types.UsageRefundRequest,
) (*types.UsageRefundView, error) {
	o, err := s.orderFor(ctx, a, "", code)
	if err != nil {
		return nil, err
	}
	return s.Request(ctx, a, o.ID, req)
}

func (s *usageRefundService) Request(
	ctx context.Context, a types.UsageRefundActor, orderID string, req types.UsageRefundRequest,
) (*types.UsageRefundView, error) {
	if _, err := s.orderFor(ctx, a, orderID, ""); err != nil {
		return nil, err
	}
	reason, err := cleanText(req.Reason, types.UsageRefundReasonMaxRunes, "reason")
	if err != nil {
		return nil, err
	}
	var r *types.UsageRefund
	firstToday := true
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		o, err := s.orders.GetOrderForUpdate(ctx, orderID)
		if err != nil {
			return err
		}
		open, err := s.repo.OpenForOrder(ctx, o.ID)
		if err != nil {
			return err
		}
		if open != nil {
			return (&refundRefusal{reason: types.UsageRefundRefusedOpen, message: "đơn đang có yêu cầu hoàn tiền " + open.RefundCode,
				details: map[string]any{"refund_id": open.ID, "refund_code": open.RefundCode}}).err()
		}
		previous, err := s.repo.List(ctx, types.UsageRefundFilter{OrderID: o.ID, Limit: 500})
		if err != nil {
			return err
		}
		// the limit stops a buyer asking again and again, not a SuperAdmin
		if !a.SuperAdmin && len(previous) >= types.UsageRefundMaxRequestsPerOrder {
			return (&refundRefusal{reason: types.UsageRefundRefusedLimit,
				message: fmt.Sprintf("đơn đã có %d yêu cầu hoàn tiền; hãy liên hệ SuperAdmin", len(previous)),
				details: map[string]any{"max": types.UsageRefundMaxRequestsPerOrder}}).err()
		}
		today := types.UsagePeriodKeysAt(s.now()).Day
		for _, p := range previous {
			if types.UsagePeriodKeysAt(p.CreatedAt).Day == today {
				firstToday = false
			}
		}
		b, refusal, err := s.compute(ctx, o)
		if err != nil {
			return err
		}
		if refusal != nil {
			return refusal.err()
		}
		now := s.now()
		r = &types.UsageRefund{
			ID: uuid.New().String(), OrderID: o.ID, OrderCode: o.OrderCode,
			ScopeType: o.ScopeType, ScopeID: o.ScopeID, PlanName: o.PlanName,
			Status: types.UsageRefundRequested, RequestedBy: a.UserID, ByAdmin: a.SuperAdmin && !ownsScope(a, o.ScopeType, o.ScopeID),
			Reason: reason, AmountVND: b.AmountVND, Breakdown: *b, CreatedAt: now, UpdatedAt: now,
		}
		// a code collision is retried (each attempt a savepoint); another
		// unique violation is the open-refund index: a concurrent request
		for attempt := 0; ; attempt++ {
			if r.RefundCode, err = newRefundCode(); err != nil {
				return err
			}
			err = s.repo.InTransaction(ctx, func(ctx context.Context) error { return s.repo.Create(ctx, r) })
			if err == nil || !isUniqueViolation(err) {
				return err
			}
			if !refundCodeCollision(err) || attempt == 4 {
				return (&refundRefusal{reason: types.UsageRefundRefusedOpen, message: "đơn đang có yêu cầu hoàn tiền"}).err()
			}
		}
	})
	if err != nil {
		return nil, err
	}
	// the reason stays on the refund row: not in the audit, not in Telegram
	s.auditRefund(ctx, a, types.AuditActionRefundRequested, r, map[string]any{"amount_vnd": r.AmountVND})
	s.notifyBuyers(ctx, a, r, "requested", "Đã gửi yêu cầu hoàn tiền "+r.RefundCode,
		fmt.Sprintf("Yêu cầu hoàn tiền đơn %s đang chờ SuperAdmin duyệt. Số tiền dự tính: %s.", r.OrderCode, formatVND(r.AmountVND)), "")
	if firstToday {
		// one alert per order and Vietnam day: asking again and again does
		// not page the SuperAdmins each time
		s.alerts.Send(ctx, TelegramAlert{
			Kind:  types.TelegramAlertRefundRequested,
			Key:   "refund_requested:" + r.OrderID + ":" + types.UsagePeriodKeysAt(r.CreatedAt).Day,
			Title: "Yêu cầu hoàn tiền mới " + r.RefundCode,
			Body:  telegramRefundLines(r),
			Link:  refundAdminLink(r),
		})
	}
	return s.detail(ctx, a, r)
}

// refundCodeCollision tells a refund_code clash from the open-refund index.
func refundCodeCollision(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "refund_code") || strings.Contains(msg, "idx_usage_refunds_code")
}

// lockIn locks refund id in the transaction of ctx and checks the actor
// may see it and that it is in one of states.
func (s *usageRefundService) lockIn(ctx context.Context, a types.UsageRefundActor, id string, states ...string) (*types.UsageRefund, error) {
	r, err := s.repo.GetForUpdate(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !canSeeRefundScope(a, r.ScopeType, r.ScopeID)) {
		return nil, refundNotFound()
	}
	if err != nil {
		return nil, err
	}
	for _, st := range states {
		if r.Status == st {
			return r, nil
		}
	}
	return nil, apperrors.NewConflictError("the refund is " + r.Status).
		WithDetails(map[string]any{"reason": types.UsageRefundRefusedState, "status": r.Status})
}

// ownPackage reports whether the SuperAdmin a is on the buyer side of r:
// they asked for it themselves, it is their personal package, or they
// administer the Tổ chức (whichever organization they work in now).
func (s *usageRefundService) ownPackage(ctx context.Context, a types.UsageRefundActor, r *types.UsageRefund) (bool, error) {
	if (r.RequestedBy == a.UserID && !r.ByAdmin) || ownsScope(a, r.ScopeType, r.ScopeID) {
		return true, nil
	}
	if r.ScopeType != types.UsageScopeTenant || s.members == nil {
		return false, nil
	}
	id, ok := parseTenantScope(r.ScopeID)
	if !ok {
		return false, nil
	}
	ms, err := s.members.ListByTenant(ctx, id)
	if err != nil {
		return false, err
	}
	for _, m := range ms {
		if m.UserID == a.UserID && m.Status == types.TenantMemberStatusActive && m.Role.IsTenantAdmin() {
			return true, nil
		}
	}
	return false, nil
}

func (s *usageRefundService) Approve(ctx context.Context, a types.UsageRefundActor, id string) (*types.UsageRefundView, error) {
	if err := requireSuperAdmin(a); err != nil {
		return nil, err
	}
	var r *types.UsageRefund
	err := s.repo.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		if r, err = s.lockIn(ctx, a, id, types.UsageRefundRequested); err != nil {
			return err
		}
		own, err := s.ownPackage(ctx, a, r)
		if err != nil {
			return err
		}
		if own {
			return apperrors.NewForbiddenError("another SuperAdmin must approve a refund of your own package").
				WithDetails(map[string]any{"reason": types.UsageRefundRefusedSelf})
		}
		if err := s.repo.LockScope(ctx, r.ScopeType, r.ScopeID); err != nil {
			return err
		}
		o, err := s.orders.GetOrderForUpdate(ctx, r.OrderID)
		if err != nil {
			return err
		}
		// recomputed now: usage went on since the request
		b, refusal, err := s.compute(ctx, o)
		if err != nil {
			return err
		}
		if refusal != nil {
			return refusal.err()
		}
		now := s.now()
		if err := s.takeBack(ctx, r, b); err != nil {
			return err
		}
		// the orders no longer count as paid time (credit, later checks)
		ids := []string{o.ID}
		for _, d := range b.Dependents {
			ids = append(ids, d.OrderID)
		}
		for _, oid := range ids {
			x := o
			if oid != o.ID {
				if x, err = s.orders.GetOrderForUpdate(ctx, oid); err != nil {
					return err
				}
			}
			refundID := r.ID
			x.RefundID, x.RefundedAt = &refundID, &now
			if err := s.orders.UpdateOrder(ctx, x); err != nil {
				return err
			}
			// the referrer's reward on it goes back (the buyer's own spent
			// reward is not refunded: refunds pay back transferred money)
			if s.referrals != nil {
				if err := s.referrals.ReverseForOrder(ctx, x); err != nil {
					return err
				}
			}
		}
		r.Status = types.UsageRefundAwaitingPayoutInfo
		r.AmountVND, r.Breakdown = b.AmountVND, *b
		r.DecidedBy, r.DecidedAt = a.UserID, &now
		r.UpdatedAt = now
		return s.repo.Update(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	// the package changed: its expiry notices no longer hold
	if s.expiry != nil {
		if _, err := s.expiry.CloseForScope(context.WithoutCancel(ctx), r.ScopeType, r.ScopeID); err != nil {
			logger.Warnf(ctx, "[Refund] %s: closing expiry notices: %v", r.RefundCode, err)
		}
	}
	s.auditRefund(ctx, a, types.AuditActionRefundApproved, r, map[string]any{
		"amount_vnd": r.AmountVND, "used_tokens": r.Breakdown.UsedTokens, "included_tokens": r.Breakdown.IncludedTokens,
		"end_mode": r.Breakdown.EndMode, "subscription_id": r.Breakdown.SubscriptionID, "invoice_issued": r.Breakdown.InvoiceIssued,
		"dependent_orders": len(r.Breakdown.Dependents),
	})
	what := "Gói đã kết thúc."
	if r.Breakdown.EndMode == types.UsageRefundEndRewind && r.Breakdown.RewindTo != nil {
		what = "Gói vẫn dùng được đến hết ngày " + formatDateVN(types.LastUsableDayVN(*r.Breakdown.RewindTo)) +
			" (thời gian đã trả trước đơn gia hạn)."
	}
	s.notifyBuyers(ctx, a, r, "approved", "Yêu cầu hoàn tiền "+r.RefundCode+" đã được duyệt",
		fmt.Sprintf("Số tiền hoàn %s cho đơn %s đang được giữ. %s Hãy gửi tài khoản nhận tiền trong trao đổi của yêu cầu hoàn tiền.",
			formatVND(r.AmountVND), r.OrderCode, what), "")
	return s.detail(ctx, a, r)
}

// takeBack ends what the order bought (see the file comment).
func (s *usageRefundService) takeBack(ctx context.Context, r *types.UsageRefund, b *types.UsageRefundBreakdown) error {
	sub, err := s.planRepo.GetSubscription(ctx, b.SubscriptionID)
	if err != nil {
		return err
	}
	sub.Plan = nil
	sub.Note = strings.TrimSpace(strings.TrimPrefix(sub.Note+"; hoàn tiền "+r.RefundCode, "; "))
	switch b.EndMode {
	case types.UsageRefundEndRewind:
		// back to the end the earlier orders paid for; the seats and add-on
		// time the renewal paid for the current period (not refunded,
		// KeptVND) stay until then, its later add-on time goes
		end := *b.RewindTo
		sub.EndsAt = &end
		if _, err := s.plans.UpdateSubscription(ctx, sub); err != nil {
			return err
		}
		return s.repo.CapAddonEnds(ctx, sub.ID, end)
	default:
		// cancelled now: the usage guard stops counting the package at once;
		// seats and add-ons go with it
		now := s.now()
		sub.Status = types.UsageSubscriptionCancelled
		sub.EndsAt = &now
		_, err := s.plans.UpdateSubscription(ctx, sub)
		return err
	}
}

func (s *usageRefundService) Reject(
	ctx context.Context, a types.UsageRefundActor, id string, d types.UsageRefundDecision,
) (*types.UsageRefundView, error) {
	if err := requireSuperAdmin(a); err != nil {
		return nil, err
	}
	reason, err := cleanText(d.Reason, types.UsageRefundReasonMaxRunes, "reason")
	if err != nil {
		return nil, err
	}
	if reason == "" {
		return nil, apperrors.NewBadRequestError("a reason is required").WithDetails(map[string]any{"reason": "refund_reason_required"})
	}
	var r *types.UsageRefund
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		if r, err = s.lockIn(ctx, a, id, types.UsageRefundRequested); err != nil {
			return err
		}
		now := s.now()
		r.Status, r.DecidedBy, r.DecidedAt, r.DecisionNote, r.UpdatedAt = types.UsageRefundRejected, a.UserID, &now, reason, now
		return s.repo.Update(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	s.auditRefund(ctx, a, types.AuditActionRefundRejected, r, nil)
	s.notifyBuyers(ctx, a, r, "rejected", "Yêu cầu hoàn tiền "+r.RefundCode+" bị từ chối", "Lý do: "+reason, "")
	return s.detail(ctx, a, r)
}

func (s *usageRefundService) Cancel(
	ctx context.Context, a types.UsageRefundActor, id string, d types.UsageRefundDecision,
) (*types.UsageRefundView, error) {
	reason, err := cleanText(d.Reason, types.UsageRefundReasonMaxRunes, "reason")
	if err != nil {
		return nil, err
	}
	states := []string{types.UsageRefundRequested}
	if a.SuperAdmin {
		states = append(states, types.UsageRefundAwaitingPayoutInfo)
	}
	var r *types.UsageRefund
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		if r, err = s.lockIn(ctx, a, id, states...); err != nil {
			return err
		}
		// an approved refund ended the package: cancelling it means the money
		// will not be paid, which needs a reason the requester can read
		if r.Status == types.UsageRefundAwaitingPayoutInfo && reason == "" {
			return apperrors.NewBadRequestError("a reason is required").WithDetails(map[string]any{"reason": "refund_reason_required"})
		}
		now := s.now()
		r.Status, r.CancelledBy, r.CancelledAt, r.CancelReason, r.UpdatedAt = types.UsageRefundCancelled, a.UserID, &now, reason, now
		return s.repo.Update(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	s.auditRefund(ctx, a, types.AuditActionRefundCancelled, r, map[string]any{"after_approval": r.DecidedAt != nil})
	body := "Yêu cầu hoàn tiền đơn " + r.OrderCode + " đã được hủy."
	if reason != "" {
		body += " Lý do: " + reason
	}
	s.notifyBuyers(ctx, a, r, "cancelled", "Yêu cầu hoàn tiền "+r.RefundCode+" đã hủy", body, "")
	return s.detail(ctx, a, r)
}

// parseTransferDate reads YYYY-MM-DD (Vietnam date, noon) or RFC 3339.
func parseTransferDate(v string, now time.Time) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return now, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", v, types.UsageLocation()); err == nil {
		return t.Add(12 * time.Hour), nil
	}
	return time.Parse(time.RFC3339, v)
}

func (s *usageRefundService) MarkPaid(
	ctx context.Context, a types.UsageRefundActor, id string, p types.UsageRefundPayment,
) (*types.UsageRefundView, error) {
	if err := requireSuperAdmin(a); err != nil {
		return nil, err
	}
	ref, err := cleanText(p.TransferRef, 128, "transfer_ref")
	if err != nil {
		return nil, err
	}
	if ref == "" {
		return nil, apperrors.NewBadRequestError("transfer_ref is required").WithDetails(map[string]any{"reason": "refund_transfer_ref_required"})
	}
	note, err := cleanText(p.Note, types.UsageRefundReasonMaxRunes, "note")
	if err != nil {
		return nil, err
	}
	now := s.now()
	at, err := parseTransferDate(p.TransferredAt, now)
	badDate := apperrors.NewBadRequestError("transferred_at must be a date (YYYY-MM-DD) from the approval to today").
		WithDetails(map[string]any{"reason": "refund_transfer_date_invalid"})
	if err != nil || at.After(now.Add(24*time.Hour)) {
		return nil, badDate
	}
	var r *types.UsageRefund
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		if r, err = s.lockIn(ctx, a, id, types.UsageRefundAwaitingPayoutInfo); err != nil {
			return err
		}
		if !payoutComplete(r) {
			return apperrors.NewConflictError("the requester has not given the account to pay to yet").
				WithDetails(map[string]any{"reason": types.UsageRefundRefusedPayoutMissing})
		}
		// a transfer is made after the approval: same Vietnam day or later
		if r.DecidedAt != nil && types.UsagePeriodKeysAt(at).Day < types.UsagePeriodKeysAt(*r.DecidedAt).Day {
			return badDate
		}
		r.Status, r.PaidBy, r.PaidAt, r.TransferRef, r.TransferredAt, r.PaidNote, r.UpdatedAt =
			types.UsageRefundPaid, a.UserID, &now, ref, &at, note, now
		return s.repo.Update(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	s.auditRefund(ctx, a, types.AuditActionRefundPaid, r, map[string]any{
		"amount_vnd": r.AmountVND, "transfer_ref": ref, "transferred_at": at.Format(time.RFC3339),
	})
	s.notifyBuyers(ctx, a, r, "paid", "Đã chuyển tiền hoàn "+r.RefundCode,
		fmt.Sprintf("SuperAdmin đã chuyển %s hoàn tiền đơn %s (mã giao dịch %s, ngày %s).",
			formatVND(r.AmountVND), r.OrderCode, ref, formatDateVN(at)), "")
	return s.detail(ctx, a, r)
}

// payoutComplete: the bank, the account number and the holder are on file.
func payoutComplete(r *types.UsageRefund) bool {
	return r.PayoutBankName != "" && r.PayoutAccountNo != "" && r.PayoutAccountName != ""
}

func (s *usageRefundService) PostMessage(
	ctx context.Context, a types.UsageRefundActor, id string, in types.UsageRefundMessageInput,
) (*types.UsageRefundView, error) {
	body, err := cleanText(in.Body, types.UsageRefundMessageMaxRunes, "body")
	if err != nil {
		return nil, err
	}
	role := types.UsageRefundAuthorAdmin
	m := &types.UsageRefundMessage{ID: uuid.New().String(), RefundID: id, AuthorID: a.UserID, Body: body}
	var r *types.UsageRefund
	payoutChanged := false
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		if r, err = s.lockIn(ctx, a, id, types.UsageRefundOpenStatuses...); err != nil {
			return err
		}
		// a SuperAdmin who also owns the scope (their own package) writes as
		// the requester
		if ownsScope(a, r.ScopeType, r.ScopeID) && !(a.SuperAdmin && r.ByAdmin) {
			role = types.UsageRefundAuthorRequester
		}
		m.AuthorRole = role
		if role == types.UsageRefundAuthorRequester {
			if err := payoutFields(m, in); err != nil {
				return err
			}
		}
		if m.Body == "" && m.BankName == "" && m.AccountNo == "" && m.AccountName == "" {
			return apperrors.NewBadRequestError("the message is empty").WithDetails(map[string]any{"reason": "refund_message_empty"})
		}
		// the details on file: what was there, each field the message gives
		// replacing it (a bank or holder alone is kept too)
		bank, no, holder := r.PayoutBankName, r.PayoutAccountNo, r.PayoutAccountName
		if m.BankName != "" {
			bank = m.BankName
		}
		if m.AccountNo != "" {
			no = m.AccountNo
		}
		if m.AccountName != "" {
			holder = m.AccountName
		}
		if no != "" && (bank == "" || holder == "") {
			return apperrors.NewBadRequestError("bank_name and account_name are required with account_no").
				WithDetails(map[string]any{"reason": "refund_account_incomplete"})
		}
		now := s.now()
		m.CreatedAt = now
		if err := s.repo.AddMessage(ctx, m); err != nil {
			return err
		}
		if bank != r.PayoutBankName || no != r.PayoutAccountNo || holder != r.PayoutAccountName {
			payoutChanged = true
			r.PayoutBankName, r.PayoutAccountNo, r.PayoutAccountName, r.PayoutSetBy = bank, no, holder, a.UserID
			if payoutComplete(r) {
				r.PayoutInfoAt = &now
			}
		}
		r.UpdatedAt = now
		return s.repo.Update(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	// the audit row says a message was posted, not what it says
	s.auditRefund(ctx, a, types.AuditActionRefundMessage, r, map[string]any{
		"message_id": m.ID, "author_role": role, "payout_changed": payoutChanged,
	})
	if role == types.UsageRefundAuthorAdmin {
		s.notifyBuyers(ctx, a, r, "message", "SuperAdmin trả lời về hoàn tiền "+r.RefundCode, refundSnippet(body, 200), m.ID)
		return s.detail(ctx, a, r)
	}
	if payoutChanged {
		// a changed account is where the money goes: the others on the
		// buyer side hear of it, with who set it
		s.notifyBuyers(ctx, a, r, "payout_changed", "Tài khoản nhận tiền hoàn "+r.RefundCode+" đã được cập nhật",
			fmt.Sprintf("%s đã đặt tài khoản nhận tiền: %s · %s · %s.", s.userName(ctx, a.UserID),
				r.PayoutBankName, maskAccount(r.PayoutAccountNo), r.PayoutAccountName), m.ID)
	}
	title := "Tin nhắn mới về hoàn tiền " + r.RefundCode
	if payoutChanged {
		title = "Người yêu cầu đã gửi tài khoản nhận tiền hoàn " + r.RefundCode
	}
	// no message text and no account in Telegram: the page has them
	s.alerts.Send(ctx, TelegramAlert{
		Kind: types.TelegramAlertRefundMessage, Key: "refund_message:" + m.ID,
		Title: title, Body: telegramRefundLines(r), Link: refundAdminLink(r),
	})
	return s.detail(ctx, a, r)
}

// maskAccount keeps the last 4 characters of an account number.
func maskAccount(no string) string {
	if len(no) <= 4 {
		return no
	}
	return strings.Repeat("•", len(no)-4) + no[len(no)-4:]
}

func (s *usageRefundService) userName(ctx context.Context, id string) string {
	if s.users != nil {
		if u, err := s.users.GetUserByID(ctx, id); err == nil && u != nil {
			return userLabel(u)
		}
	}
	return id
}

// payoutFields validates the optional payout details of a requester's
// message (each field may come alone; an account number is 4–32 letters
// and digits, spaces dropped).
func payoutFields(m *types.UsageRefundMessage, in types.UsageRefundMessageInput) error {
	bank, err := cleanText(in.BankName, 128, "bank_name")
	if err != nil {
		return err
	}
	holder, err := cleanText(in.AccountName, 128, "account_name")
	if err != nil {
		return err
	}
	no := strings.Join(strings.Fields(in.AccountNo), "")
	if no != "" {
		if len(no) < 4 || len(no) > 32 {
			return apperrors.NewBadRequestError("account_no must be 4–32 characters").WithDetails(map[string]any{"reason": "refund_account_invalid"})
		}
		for _, c := range no {
			if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
				return apperrors.NewBadRequestError("account_no may only contain letters and digits").WithDetails(map[string]any{"reason": "refund_account_invalid"})
			}
		}
	}
	m.BankName, m.AccountNo, m.AccountName = bank, no, holder
	return nil
}

// refundSnippet cuts a message for a notice, with an ellipsis.
func refundSnippet(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return truncateRunes(s, n) + "…"
}

// ---- side effects -----------------------------------------------------------------

func refundAdminLink(r *types.UsageRefund) string {
	return "/platform/admin?section=billing&tab=refunds&refund=" + r.ID
}

func refundBuyerLink() string { return emailBuyPlanPath }

// telegramRefundLines: the codes and the amount only — no reason, no
// message, no account (free text and bank details stay in the app).
func telegramRefundLines(r *types.UsageRefund) string {
	return strings.Join([]string{
		"Đơn: " + r.OrderCode,
		"Số tiền hoàn: " + formatVND(r.AmountVND),
	}, "\n")
}

// PurgeClosedPayoutDetails clears the payout details of refunds closed more
// than UsageRefundPayoutRetentionDays ago.
func (s *usageRefundService) PurgeClosedPayoutDetails(ctx context.Context) (int64, error) {
	return s.repo.PurgeClosedPayout(ctx, s.now().AddDate(0, 0, -types.UsageRefundPayoutRetentionDays))
}

// StartRefundPayoutPurge runs PurgeClosedPayoutDetails every interval
// (first run after a minute); stop ends the loop.
func StartRefundPayoutPurge(svc interfaces.UsageRefundService, interval time.Duration) (stop func()) {
	done := make(chan struct{})
	go func() {
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-done:
				return
			case <-timer.C:
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				if n, err := svc.PurgeClosedPayoutDetails(ctx); err != nil {
					logger.Warnf(ctx, "[Refund] purging payout details: %v", err)
				} else if n > 0 {
					logger.Infof(ctx, "[Refund] payout details cleared on %d closed refund(s)", n)
				}
				cancel()
				timer.Reset(interval)
			}
		}
	}()
	var once bool
	return func() {
		if !once {
			once = true
			close(done)
		}
	}
}

// refundRecipients: the buyer side (the person; the active admins of the Tổ
// chức and whoever asked), without the actor.
func (s *usageRefundService) refundRecipients(ctx context.Context, a types.UsageRefundActor, r *types.UsageRefund) []string {
	var ids []string
	switch r.ScopeType {
	case types.UsageScopeUser:
		ids = []string{r.ScopeID}
	case types.UsageScopeTenant:
		if !r.ByAdmin && r.RequestedBy != "" {
			ids = append(ids, r.RequestedBy)
		}
		if id, ok := parseTenantScope(r.ScopeID); ok && s.members != nil {
			ms, err := s.members.ListByTenant(ctx, id)
			if err != nil {
				logger.Warnf(ctx, "[Refund] %s: members: %v", r.RefundCode, err)
			}
			for _, m := range ms {
				if m.Status == types.TenantMemberStatusActive && m.Role.IsTenantAdmin() {
					ids = append(ids, m.UserID)
				}
			}
		}
	}
	if len(ids) == 0 || s.users == nil {
		return nil
	}
	users, err := s.users.GetUsersByIDs(ctx, ids)
	if err != nil {
		logger.Warnf(ctx, "[Refund] %s: users: %v", r.RefundCode, err)
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, id := range ids {
		if u := users[id]; u != nil && u.IsActive && !seen[id] && id != a.UserID {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// notifyBuyers writes the in-app refund_update notice; best-effort.
func (s *usageRefundService) notifyBuyers(
	ctx context.Context, a types.UsageRefundActor, r *types.UsageRefund, event, title, body, suffix string,
) {
	if s.notifications == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	payload, _ := json.Marshal(types.UserNotificationRefundPayload{
		RefundID: r.ID, RefundCode: r.RefundCode, OrderCode: r.OrderCode, Status: r.Status,
		Event: event, AmountVND: r.AmountVND, ScopeType: r.ScopeType,
	})
	tenantID := uint64(0)
	if r.ScopeType == types.UsageScopeTenant {
		tenantID, _ = parseTenantScope(r.ScopeID)
	}
	for _, uid := range s.refundRecipients(ctx, a, r) {
		key := fmt.Sprintf("%s:%s:%s:%s:%s", types.UserNotificationRefundUpdate, r.ID, event, suffix, uid)
		if _, err := s.notifications.Create(ctx, &types.UserNotification{
			ID: uuid.New().String(), TenantID: tenantID, UserID: uid, Kind: types.UserNotificationRefundUpdate,
			Title: title, Body: body, Link: refundBuyerLink(), Payload: types.JSON(payload),
			DedupeKey: key, CreatedAt: s.now(),
		}); err != nil {
			logger.Warnf(ctx, "[Refund] %s: notifying %s: %v", r.RefundCode, uid, err)
		}
	}
}

func (s *usageRefundService) auditRefund(
	ctx context.Context, a types.UsageRefundActor, action types.AuditAction, r *types.UsageRefund, details map[string]any,
) {
	logger.Infof(ctx, "[Refund] %s: %s (order %s) by %s", action, r.RefundCode, r.OrderCode, a.UserID)
	if s.audit == nil {
		return
	}
	if details == nil {
		details = map[string]any{}
	}
	details["refund_code"], details["order_code"], details["status"] = r.RefundCode, r.OrderCode, r.Status
	raw, _ := json.Marshal(details)
	role := "user"
	switch {
	case a.SuperAdmin:
		role = "system_admin"
	case a.TenantAdmin:
		role = "tenant_admin"
	}
	if err := s.audit.Log(context.WithoutCancel(ctx), &types.AuditLog{
		TenantID: types.PlatformTenantID, ActorUserID: a.UserID, ActorRole: role,
		Action: action, ScopeType: "billing", ScopeID: r.ScopeID,
		TargetType: "usage_refund", TargetID: r.ID, Outcome: types.AuditOutcomeSuccess,
		Details: types.JSON(raw),
	}); err != nil {
		logger.Warnf(ctx, "[Refund] audit of %s: %v", r.RefundCode, err)
	}
}
