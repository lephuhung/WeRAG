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
//   - A paid plan order (kind "plan": a fresh plan, a renewal or a plan
//     change) whose package is still active and whose time has not run out.
//     Add-on and seat orders have no token quota of their own (they ride on
//     the plan's) and are refused; so is a plan order with a later paid
//     order on the same package (a renewal, add-ons, seats bought after it),
//     since taking its time back would take theirs too: the newest order is
//     refunded first.
//   - Paid = what the order transferred (TotalVND, after promo codes) plus
//     the plan-change credit it used (CreditVND: the replaced package's
//     unused paid days, paid earlier and not refundable any more).
//   - Tokens included = the package's token limit (its override, else the
//     plan's; a month limit, else a day limit) × the months (or calendar
//     days) the order bought × its seats in seat mode. No token limit
//     (unlimited, questions only) = refused: there is nothing to prorate.
//   - Tokens used = the "tokens" day counters the usage guard counts for the
//     package (the Tổ chức's for an organization package, the person's for
//     a personal one) over the order's own time, from its start to now. A
//     day is counted whole (the first day includes what was used before the
//     purchase that day).
//   - Amount = floor(paid × (included − min(used, included)) ÷ included).
//   - Approval: an order whose time has started cancels the package now
//     (seats and add-ons go with it); a renewal paid ahead (its time not
//     started) moves the package's end back to where it was, keeps the
//     earlier paid time, and takes back the seats and add-on time the
//     renewal added.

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
	now           func() time.Time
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
) interfaces.UsageRefundService {
	return &usageRefundService{
		repo: repo, orders: orders, planRepo: planRepo, plans: plans, users: users, members: members,
		tenants: tenants, notifications: notifications, audit: audit, alerts: alerts, now: time.Now,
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

// orderPeriod is the time the order bought.
func orderPeriod(o *types.UsageOrder) (start, end time.Time, ok bool) {
	switch {
	case o.PeriodStartsAt != nil:
		start = *o.PeriodStartsAt
	case o.PaidAt != nil:
		start = *o.PaidAt
	default:
		return time.Time{}, time.Time{}, false
	}
	if o.ResultEndsAt != nil {
		end = *o.ResultEndsAt
	} else {
		end = types.SubscriptionEndVN(start, max(o.Months, 1))
	}
	return start, end, end.After(start)
}

// compute works out the refund of o now (nil refusal = eligible).
func (s *usageRefundService) compute(ctx context.Context, o *types.UsageOrder) (*types.UsageRefundBreakdown, *refundRefusal, error) {
	now := s.now()
	if o.Status != types.UsageOrderPaid {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNotPaid, message: "chỉ hoàn tiền được đơn đã thanh toán"}, nil
	}
	if o.Kind != "" && o.Kind != types.UsageOrderKindPlan {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedKind,
			message: "đơn mua thêm chỗ hoặc trợ lý chuyên ngành không có hạn mức token riêng nên hệ thống không tự tính được số tiền hoàn"}, nil
	}
	paid := o.TotalVND + o.CreditVND
	if paid <= 0 {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNothingPaid, message: "đơn không có số tiền đã trả để hoàn"}, nil
	}
	done, err := s.repo.PaidForOrder(ctx, o.ID)
	if err != nil {
		return nil, nil, err
	}
	if done {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedAlreadyPaid, message: "đơn này đã được duyệt hoàn tiền"}, nil
	}
	if o.SubscriptionID == nil || *o.SubscriptionID == "" {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNoSub, message: "gói của đơn không còn hiệu lực"}, nil
	}
	sub, err := s.planRepo.GetSubscription(ctx, *o.SubscriptionID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNoSub, message: "gói của đơn không còn hiệu lực"}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !sub.IsCurrentAt(now) {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedNoSub, message: "gói của đơn không còn hiệu lực"}, nil
	}
	start, end, ok := orderPeriod(o)
	if !ok || !end.After(now) {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedPeriodOver, message: "thời gian đơn đã mua đã hết"}, nil
	}
	// the newest order of the package is refunded first
	others, err := s.repo.PaidOrdersOfSubscription(ctx, sub.ID)
	if err != nil {
		return nil, nil, err
	}
	var later []string
	for _, x := range others {
		if x.ID == o.ID {
			continue
		}
		if paidAfter(x, o) {
			later = append(later, x.OrderCode)
		}
	}
	if len(later) > 0 {
		return nil, &refundRefusal{reason: types.UsageRefundRefusedLaterOrder,
			message: "gói còn đơn thanh toán sau đơn này (" + strings.Join(later, ", ") + "); hãy hoàn đơn mới nhất trước",
			details: map[string]any{"order_codes": later}}, nil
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
		PaidVND: paid, TotalVND: o.TotalVND, CreditVND: o.CreditVND,
		LimitTokens: limit, LimitPeriod: period, Periods: periods, Units: units,
		IncludedTokens: limit * periods * units,
		PeriodStartsAt: start, PeriodEndsAt: end, SubscriptionID: sub.ID,
		InvoiceIssued: o.InvoiceIssuedAt != nil, ComputedAt: now,
	}
	b.CountedScope, b.CountedScopeID = o.ScopeType, o.ScopeID
	if now.Before(start) {
		// a renewal paid ahead: nothing of it used yet
		b.EndMode = types.UsageRefundEndRewind
		rewind := start
		b.RewindTo = &rewind
		b.UsedUntil = start
	} else {
		b.EndMode = types.UsageRefundEndNow
		b.UsedUntil = now
		if end.Before(now) {
			b.UsedUntil = end
		}
		from := types.UsagePeriodKeysAt(start).Day
		to := types.UsagePeriodKeysAt(b.UsedUntil.Add(-time.Nanosecond)).Day
		used, err := s.repo.SumDayTokens(ctx, b.CountedScope, b.CountedScopeID, from, to)
		if err != nil {
			return nil, nil, err
		}
		b.UsedTokens = used
	}
	b.AmountVND, b.UsedRatio = proRataRefund(paid, b.IncludedTokens, b.UsedTokens)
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
		b, refusal, err := s.compute(ctx, o)
		if err != nil {
			return err
		}
		if refusal != nil {
			return refusal.err()
		}
		code, err := newRefundCode()
		if err != nil {
			return err
		}
		now := s.now()
		r = &types.UsageRefund{
			ID: uuid.New().String(), RefundCode: code, OrderID: o.ID, OrderCode: o.OrderCode,
			ScopeType: o.ScopeType, ScopeID: o.ScopeID, PlanName: o.PlanName,
			Status: types.UsageRefundRequested, RequestedBy: a.UserID, ByAdmin: a.SuperAdmin && !ownsScope(a, o.ScopeType, o.ScopeID),
			Reason: reason, AmountVND: b.AmountVND, Breakdown: *b, CreatedAt: now, UpdatedAt: now,
		}
		return s.repo.InTransaction(ctx, func(ctx context.Context) error { return s.repo.Create(ctx, r) })
	})
	if err != nil {
		if isUniqueViolation(err) {
			return nil, (&refundRefusal{reason: types.UsageRefundRefusedOpen, message: "đơn đang có yêu cầu hoàn tiền"}).err()
		}
		return nil, err
	}
	s.auditRefund(ctx, a, types.AuditActionRefundRequested, r, map[string]any{"reason": reason})
	s.notifyBuyers(ctx, a, r, "requested", "Đã gửi yêu cầu hoàn tiền "+r.RefundCode,
		fmt.Sprintf("Yêu cầu hoàn tiền đơn %s đang chờ SuperAdmin duyệt. Số tiền dự tính: %s.", r.OrderCode, formatVND(r.AmountVND)), "")
	s.alerts.Send(ctx, TelegramAlert{
		Kind: types.TelegramAlertRefundRequested, Key: "refund_requested:" + r.ID,
		Title: fmt.Sprintf("Yêu cầu hoàn tiền %s (đơn %s)", r.RefundCode, r.OrderCode),
		Body:  s.telegramRefundLines(ctx, r, reasonLine(reason)),
		Link:  refundAdminLink(r),
	})
	return s.detail(ctx, a, r)
}

func reasonLine(reason string) string {
	if reason == "" {
		return ""
	}
	return "Lý do: " + reason
}

// lockOpen locks refund id in the transaction of ctx and checks the actor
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
		if err := s.takeBack(ctx, r, o, b); err != nil {
			return err
		}
		now := s.now()
		r.Status = types.UsageRefundAwaitingPayoutInfo
		r.AmountVND, r.Breakdown = b.AmountVND, *b
		r.DecidedBy, r.DecidedAt = a.UserID, &now
		r.UpdatedAt = now
		return s.repo.Update(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	s.auditRefund(ctx, a, types.AuditActionRefundApproved, r, map[string]any{
		"amount_vnd": r.AmountVND, "used_tokens": r.Breakdown.UsedTokens, "included_tokens": r.Breakdown.IncludedTokens,
		"end_mode": r.Breakdown.EndMode, "subscription_id": r.Breakdown.SubscriptionID, "invoice_issued": r.Breakdown.InvoiceIssued,
	})
	s.notifyBuyers(ctx, a, r, "approved", "Yêu cầu hoàn tiền "+r.RefundCode+" đã được duyệt",
		fmt.Sprintf("Số tiền hoàn %s cho đơn %s đang được giữ. Gói đã kết thúc. Hãy gửi số tài khoản nhận tiền trong trao đổi của yêu cầu hoàn tiền.",
			formatVND(r.AmountVND), r.OrderCode), "")
	return s.detail(ctx, a, r)
}

// takeBack ends what the order bought (see the file comment).
func (s *usageRefundService) takeBack(ctx context.Context, r *types.UsageRefund, o *types.UsageOrder, b *types.UsageRefundBreakdown) error {
	sub, err := s.planRepo.GetSubscription(ctx, b.SubscriptionID)
	if err != nil {
		return err
	}
	sub.Plan = nil
	sub.Note = strings.TrimSpace(strings.TrimPrefix(sub.Note+"; hoàn tiền "+r.RefundCode, "; "))
	switch b.EndMode {
	case types.UsageRefundEndRewind:
		end := *b.RewindTo
		if sub.Mode == types.UsageModeSeat && o.PricedSeats != nil && *o.PricedSeats < sub.Seats {
			n, err := s.planRepo.CountSeats(ctx, sub.ID)
			if err != nil {
				return err
			}
			if n > int64(*o.PricedSeats) {
				return (&refundRefusal{reason: types.UsageRefundRefusedSeatsAssigned,
					message: fmt.Sprintf("đơn gia hạn đã thêm chỗ: gói đang giao %d chỗ, cần thu hồi bớt về %d chỗ trước khi duyệt", n, *o.PricedSeats),
					details: map[string]any{"assigned": n, "seats": *o.PricedSeats}}).err()
			}
			sub.Seats = *o.PricedSeats
		}
		sub.EndsAt = &end
		if _, err := s.plans.UpdateSubscription(ctx, sub); err != nil {
			return err
		}
		return s.repo.CapAddonEnds(ctx, sub.ID, end)
	default:
		// cancelled now: the usage guard stops counting the package at once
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
	s.auditRefund(ctx, a, types.AuditActionRefundRejected, r, map[string]any{"reason": reason})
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
	s.auditRefund(ctx, a, types.AuditActionRefundCancelled, r, map[string]any{"reason": reason, "after_approval": r.DecidedAt != nil})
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
	if err != nil || at.After(now.Add(24*time.Hour)) {
		return nil, apperrors.NewBadRequestError("transferred_at must be a date (YYYY-MM-DD), not in the future").
			WithDetails(map[string]any{"reason": "refund_transfer_date_invalid"})
	}
	var r *types.UsageRefund
	err = s.repo.InTransaction(ctx, func(ctx context.Context) error {
		var err error
		if r, err = s.lockIn(ctx, a, id, types.UsageRefundAwaitingPayoutInfo); err != nil {
			return err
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
		if m.Body == "" && !m.HasPayoutInfo() {
			return apperrors.NewBadRequestError("the message is empty").WithDetails(map[string]any{"reason": "refund_message_empty"})
		}
		now := s.now()
		m.CreatedAt = now
		if err := s.repo.AddMessage(ctx, m); err != nil {
			return err
		}
		if m.HasPayoutInfo() {
			r.PayoutBankName, r.PayoutAccountNo, r.PayoutAccountName, r.PayoutInfoAt = m.BankName, m.AccountNo, m.AccountName, &now
		}
		r.UpdatedAt = now
		return s.repo.Update(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	// the audit row says a message was posted, not what it says
	s.auditRefund(ctx, a, types.AuditActionRefundMessage, r, map[string]any{
		"message_id": m.ID, "author_role": role, "payout_info": m.HasPayoutInfo(),
	})
	if role == types.UsageRefundAuthorAdmin {
		s.notifyBuyers(ctx, a, r, "message", "SuperAdmin trả lời về hoàn tiền "+r.RefundCode, refundSnippet(body, 200), m.ID)
	} else {
		extra := "Tin nhắn: " + refundSnippet(body, 300)
		if m.HasPayoutInfo() {
			// the account number stays in the app, never in Telegram
			extra = "Người yêu cầu đã gửi thông tin tài khoản nhận tiền.\n" + extra
		}
		s.alerts.Send(ctx, TelegramAlert{
			Kind: types.TelegramAlertRefundMessage, Key: "refund_message:" + m.ID,
			Title: fmt.Sprintf("Tin nhắn mới về hoàn tiền %s (đơn %s)", r.RefundCode, r.OrderCode),
			Body:  s.telegramRefundLines(ctx, r, extra),
			Link:  refundAdminLink(r),
		})
	}
	return s.detail(ctx, a, r)
}

// payoutFields validates the optional payout details of a requester's
// message: an account number needs the bank and the holder's name.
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
	if no == "" {
		return nil
	}
	if len(no) < 4 || len(no) > 32 {
		return apperrors.NewBadRequestError("account_no must be 4–32 characters").WithDetails(map[string]any{"reason": "refund_account_invalid"})
	}
	for _, c := range no {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
			return apperrors.NewBadRequestError("account_no may only contain letters and digits").WithDetails(map[string]any{"reason": "refund_account_invalid"})
		}
	}
	if bank == "" || holder == "" {
		return apperrors.NewBadRequestError("bank_name and account_name are required with account_no").
			WithDetails(map[string]any{"reason": "refund_account_incomplete"})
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

func (s *usageRefundService) telegramRefundLines(ctx context.Context, r *types.UsageRefund, extra ...string) string {
	who := "Cá nhân "
	if r.ScopeType == types.UsageScopeTenant {
		who = "Tổ chức "
	}
	b := r.Breakdown
	lines := []string{
		who + s.scopeName(ctx, r.ScopeType, r.ScopeID),
		"Gói: " + r.PlanName,
		fmt.Sprintf("Đã trả: %s · đã dùng %s/%s token (%.1f%%)", formatVND(b.PaidVND),
			formatTokenCount(b.UsedTokens), formatTokenCount(b.IncludedTokens), b.UsedRatio*100),
		"Số tiền hoàn: " + formatVND(r.AmountVND),
	}
	for _, e := range extra {
		if e != "" {
			lines = append(lines, e)
		}
	}
	return strings.Join(lines, "\n")
}

// formatTokenCount writes 1250000 as "1.250.000".
func formatTokenCount(n int64) string {
	return strings.TrimSuffix(formatVND(n), " đ")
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
