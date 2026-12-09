package service

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// billingPackageNotices decorates the billing service: once a plan order is
// paid — confirmed by a SuperAdmin (web or Telegram), matched by the
// payment webhook (late transfers included), or reopened and settled — the expiry
// notices (package_expiring / package_expired) about the package of the
// order's scope are marked read, since that package was just renewed or
// replaced. Add-on and seat orders leave the package's end alone, so they
// close nothing. Best-effort: the order stands either way.
type billingPackageNotices struct {
	interfaces.UsageBillingService
	notices *PackageExpiryNotifier
}

// NewBillingPackageNotices wraps the billing service (composed by
// NewBillingNotifications).
func NewBillingPackageNotices(inner interfaces.UsageBillingService, notices *PackageExpiryNotifier) interfaces.UsageBillingService {
	return &billingPackageNotices{UsageBillingService: inner, notices: notices}
}

// paid closes the notices of v's scope when v is a paid plan order.
func (b *billingPackageNotices) paid(ctx context.Context, v *types.UsageOrderView) {
	if b.notices == nil || v == nil || v.UsageOrder == nil || v.Status != types.UsageOrderPaid {
		return
	}
	if v.Kind == types.UsageOrderKindAddon || v.Kind == types.UsageOrderKindSeats {
		return
	}
	if n, err := b.notices.CloseForScope(context.WithoutCancel(ctx), v.ScopeType, v.ScopeID); err != nil {
		logger.Warnf(ctx, "[PackageExpiry] order %s paid: closing notices: %v", v.OrderCode, err)
	} else if n > 0 {
		logger.Infof(ctx, "[PackageExpiry] order %s paid: %d expiry notice(s) read", v.OrderCode, n)
	}
}

// CreateOrder: orders start pending today (a 0-đồng one waits for a
// SuperAdmin); covered should one ever be paid at creation.
func (b *billingPackageNotices) CreateOrder(
	ctx context.Context, req types.UsageQuoteRequest, scopeID, createdBy string,
) (*types.UsageOrderView, error) {
	v, err := b.UsageBillingService.CreateOrder(ctx, req, scopeID, createdBy)
	if err == nil {
		b.paid(ctx, v)
	}
	return v, err
}

func (b *billingPackageNotices) ConfirmOrder(ctx context.Context, id, confirmedBy string) (*types.UsageOrderView, error) {
	v, err := b.UsageBillingService.ConfirmOrder(ctx, id, confirmedBy)
	if err == nil {
		b.paid(ctx, v)
	}
	return v, err
}

func (b *billingPackageNotices) RecordPayment(
	ctx context.Context, req types.UsagePaymentWebhookRequest, raw []byte,
) (*types.UsagePaymentResult, error) {
	r, err := b.UsageBillingService.RecordPayment(ctx, req, raw)
	if err == nil && r != nil && !r.Duplicate && r.Transaction != nil && r.Transaction.Status == types.UsagePaymentMatched {
		b.paid(ctx, r.Order)
	}
	return r, err
}

func (b *billingPackageNotices) ReopenOrder(ctx context.Context, id string, force bool) (*types.UsageOrderView, error) {
	v, err := b.UsageBillingService.ReopenOrder(ctx, id, force)
	if err == nil {
		b.paid(ctx, v)
	}
	return v, err
}

// planPackageNotices decorates the usage plan service the same way for a
// SuperAdmin who gives or extends a package by hand ("Gán gói", editing the
// end): once the scope's package is current again, the expiry notices about
// it are read. A notice due for the new end is written by the next run.
type planPackageNotices struct {
	interfaces.UsagePlanService
	notices *PackageExpiryNotifier
	now     func() time.Time
}

// NewPlanPackageNotices wraps the usage plan service.
func NewPlanPackageNotices(inner interfaces.UsagePlanService, notices *PackageExpiryNotifier) interfaces.UsagePlanService {
	return &planPackageNotices{UsagePlanService: inner, notices: notices, now: time.Now}
}

func (p *planPackageNotices) current(ctx context.Context, v *types.UsageSubscriptionView) {
	if p.notices == nil || v == nil || v.UsageSubscription == nil || !v.IsCurrentAt(p.now()) {
		return
	}
	if n, err := p.notices.CloseForScope(context.WithoutCancel(ctx), v.ScopeType, v.ScopeID); err != nil {
		logger.Warnf(ctx, "[PackageExpiry] subscription %s set by hand: closing notices: %v", v.ID, err)
	} else if n > 0 {
		logger.Infof(ctx, "[PackageExpiry] subscription %s set by hand: %d expiry notice(s) read", v.ID, n)
	}
}

func (p *planPackageNotices) CreateSubscription(ctx context.Context, sub *types.UsageSubscription) (*types.UsageSubscriptionView, error) {
	v, err := p.UsagePlanService.CreateSubscription(ctx, sub)
	if err == nil {
		p.current(ctx, v)
	}
	return v, err
}

func (p *planPackageNotices) UpdateSubscription(ctx context.Context, sub *types.UsageSubscription) (*types.UsageSubscriptionView, error) {
	v, err := p.UsagePlanService.UpdateSubscription(ctx, sub)
	if err == nil {
		p.current(ctx, v)
	}
	return v, err
}
