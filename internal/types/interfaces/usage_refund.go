package interfaces

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

// UsageRefundRepository stores refunds and their threads, and reads what
// the refund computation needs.
type UsageRefundRepository interface {
	// InTransaction runs fn in one transaction; the billing and usage plan
	// repositories called with fn's ctx write in it too.
	InTransaction(ctx context.Context, fn func(ctx context.Context) error) error
	// LockScope serialises with order settlement of the same scope (the
	// billing repository's lock) until the transaction of ctx ends.
	LockScope(ctx context.Context, scopeType, scopeID string) error

	Create(ctx context.Context, r *types.UsageRefund) error
	Get(ctx context.Context, id string) (*types.UsageRefund, error)
	// GetForUpdate reads a refund and locks it for the transaction.
	GetForUpdate(ctx context.Context, id string) (*types.UsageRefund, error)
	// OpenForOrder returns the order's open refund (nil when none).
	OpenForOrder(ctx context.Context, orderID string) (*types.UsageRefund, error)
	// PaidForOrder reports whether a refund of the order was approved
	// (held, paid, or cancelled after the approval).
	PaidForOrder(ctx context.Context, orderID string) (bool, error)
	List(ctx context.Context, filter types.UsageRefundFilter) ([]*types.UsageRefund, error)
	Update(ctx context.Context, r *types.UsageRefund) error
	Summary(ctx context.Context) (*types.UsageRefundSummary, error)

	AddMessage(ctx context.Context, m *types.UsageRefundMessage) error
	ListMessages(ctx context.Context, refundID string) ([]*types.UsageRefundMessage, error)

	// CountForOrder counts the refunds ever opened for an order.
	CountForOrder(ctx context.Context, orderID string) (int64, error)
	// PurgeClosedPayout clears the payout details (refund row and thread
	// messages) of refunds closed (paid, rejected, cancelled) before
	// `before`; returns the refunds cleared.
	PurgeClosedPayout(ctx context.Context, before time.Time) (int64, error)

	// SumDayTokens sums the "tokens" day counters of one scope id under
	// each of scopeTypes for the Vietnam days fromDay..toDay (YYYY-MM-DD,
	// both included).
	SumDayTokens(ctx context.Context, scopeTypes []string, scopeID, fromDay, toDay string) (int64, error)
	// PaidOrdersOfSubscription lists the paid, not refunded orders applied
	// to a subscription, oldest paid first.
	PaidOrdersOfSubscription(ctx context.Context, subscriptionID string) ([]*types.UsageOrder, error)
	// CapAddonEnds shortens the add-on rights of a subscription that end
	// after `end` to `end` (a renewal taken back).
	CapAddonEnds(ctx context.Context, subscriptionID string, end time.Time) error
}

// UsageRefundService runs the refund flow. Every call checks the actor:
// the buyer side (the person for a personal package, an admin of the Tổ
// chức for an organization package) requests, writes in the thread and
// may withdraw a request not decided yet; SuperAdmins see everything,
// approve, reject, mark paid, cancel. Others get 404.
type UsageRefundService interface {
	// Quote computes the refund of a paid order now (eligible or why not).
	Quote(ctx context.Context, actor types.UsageRefundActor, orderID string) (*types.UsageRefundQuote, error)
	// QuoteByCode is Quote for an order code.
	QuoteByCode(ctx context.Context, actor types.UsageRefundActor, orderCode string) (*types.UsageRefundQuote, error)
	// Request opens a refund of the order (409 with a reason when it cannot
	// be computed or one is open).
	Request(ctx context.Context, actor types.UsageRefundActor, orderID string, req types.UsageRefundRequest) (*types.UsageRefundView, error)
	RequestByCode(ctx context.Context, actor types.UsageRefundActor, orderCode string, req types.UsageRefundRequest) (*types.UsageRefundView, error)
	Get(ctx context.Context, actor types.UsageRefundActor, id string) (*types.UsageRefundView, error)
	// ListForScope lists the refunds of one scope the actor may see.
	ListForScope(ctx context.Context, actor types.UsageRefundActor, scopeType, scopeID string) ([]*types.UsageRefundView, error)
	// List is the SuperAdmin queue.
	List(ctx context.Context, actor types.UsageRefundActor, filter types.UsageRefundFilter) ([]*types.UsageRefundView, error)
	Summary(ctx context.Context, actor types.UsageRefundActor) (*types.UsageRefundSummary, error)
	// Approve recomputes the amount, ends what the order bought and holds
	// the amount (awaiting_payout_info).
	Approve(ctx context.Context, actor types.UsageRefundActor, id string) (*types.UsageRefundView, error)
	Reject(ctx context.Context, actor types.UsageRefundActor, id string, d types.UsageRefundDecision) (*types.UsageRefundView, error)
	// Cancel: the requester withdraws a request not decided yet, or a
	// SuperAdmin cancels a request or a held refund (reason required).
	Cancel(ctx context.Context, actor types.UsageRefundActor, id string, d types.UsageRefundDecision) (*types.UsageRefundView, error)
	MarkPaid(ctx context.Context, actor types.UsageRefundActor, id string, p types.UsageRefundPayment) (*types.UsageRefundView, error)
	PostMessage(ctx context.Context, actor types.UsageRefundActor, id string, in types.UsageRefundMessageInput) (*types.UsageRefundView, error)
	// PurgeClosedPayoutDetails clears the payout details of refunds closed
	// more than UsageRefundPayoutRetentionDays ago (background job).
	PurgeClosedPayoutDetails(ctx context.Context) (int64, error)
}
