package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// The people who can renew a package get in-app notices (user_notifications)
// when it is about to end (the same 14 / 7 / 1-day thresholds as the email
// reminders) and once when it has ended without a renewal. For a personal
// package that is its owner, for a Tổ chức package its active admins (the
// members cannot buy; their banner tells them to ask an admin). The notices
// do not depend on SMTP: email is an extra channel, not the source.

const (
	// PackageExpiryNoticeInterval: how often packages are looked at.
	PackageExpiryNoticeInterval = time.Hour
	// packageExpiredNoticeWindow: a package that ended this long ago or
	// less, still not renewed, gets the "ended" notice (a backend that was
	// down when it ended still tells).
	packageExpiredNoticeWindow = 7 * 24 * time.Hour
	packageExpiryRunTimeout    = 5 * time.Minute
)

// packageBillingPath is the "Mua hoặc gia hạn gói" page opened on the scope
// (and on the plan while it is still sold) to renew.
func packageBillingPath(sub *types.UsageSubscription) string {
	q := url.Values{}
	q.Set("scope", sub.ScopeType)
	if sub.Plan.SoldOnline() && sub.Plan.IsActive {
		q.Set("plan", sub.PlanID)
	}
	return emailBuyPlanPath + "?" + q.Encode()
}

// PackageExpiryNotifier writes the package expiry notices.
type PackageExpiryNotifier struct {
	store         interfaces.EmailNotificationRepository
	users         interfaces.UserRepository
	members       interfaces.TenantMemberRepository
	tenants       interfaces.TenantRepository
	notifications interfaces.UserNotificationRepository
	now           func() time.Time
}

// NewPackageExpiryNotifier creates the notifier.
func NewPackageExpiryNotifier(
	store interfaces.EmailNotificationRepository,
	users interfaces.UserRepository,
	members interfaces.TenantMemberRepository,
	tenants interfaces.TenantRepository,
	notifications interfaces.UserNotificationRepository,
) *PackageExpiryNotifier {
	return &PackageExpiryNotifier{
		store: store, users: users, members: members, tenants: tenants, notifications: notifications, now: time.Now,
	}
}

// packageExpiryKey is unique per person, subscription, period end and
// threshold (0 = the "ended" notice): a renewal moves the end, so the next
// period is told again, and a repeated run never notifies twice. It starts
// with the package's scope (packageScopeKeyPrefix), so a paid renewal can
// read every notice of that scope at once.
func packageExpiryKey(userID string, sub *types.UsageSubscription, days int) string {
	kind := types.UserNotificationPackageExpiring
	if days == 0 {
		kind = types.UserNotificationPackageExpired
	}
	return fmt.Sprintf("%s%s:%d:%d:%s", packageScopeKeyPrefix(kind, sub.ScopeType, sub.ScopeID), sub.ID, sub.EndsAt.Unix(), days, userID)
}

// packageScopeKeyPrefix starts the keys of kind's notices about the package
// of one scope (a person or a Tổ chức).
func packageScopeKeyPrefix(kind, scopeType, scopeID string) string {
	return fmt.Sprintf("%s:%s:%s:", kind, scopeType, scopeID)
}

// CloseForScope reads every unread expiry notice about the package of the
// scope, for everyone who got one: called once a plan order of the scope is
// paid (renewed or replaced), so "sắp hết hạn" / "đã hết hạn" of the old
// period does not linger in the bell. A notice due for the new period is
// written by a later run as usual.
func (p *PackageExpiryNotifier) CloseForScope(ctx context.Context, scopeType, scopeID string) (int64, error) {
	if scopeType == "" || scopeID == "" {
		return 0, nil
	}
	now := p.now()
	var total int64
	for _, kind := range []string{types.UserNotificationPackageExpiring, types.UserNotificationPackageExpired} {
		n, err := p.notifications.CloseByKeyPrefix(ctx, kind, packageScopeKeyPrefix(kind, scopeType, scopeID), now)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// Run writes the notices due now and returns how many were created.
func (p *PackageExpiryNotifier) Run(ctx context.Context) (int, error) {
	now := p.now()
	subs, err := p.store.ListSubscriptionsEndingBetween(ctx, now.Add(-packageExpiredNoticeWindow), now.Add(expiryReminderLookahead))
	if err != nil {
		return 0, err
	}
	created := 0
	for _, sub := range subs {
		if sub.EndsAt == nil || skipExpiryReminder(sub) {
			continue
		}
		usable := types.UsableDaysLeftVN(now, *sub.EndsAt)
		threshold := 0
		if sub.EndsAt.After(now) {
			threshold = types.DueExpiryReminder(usable - 1)
			if threshold == 0 {
				continue
			}
		}
		recipients, err := p.recipients(ctx, sub)
		if err != nil {
			logger.Warnf(ctx, "[PackageExpiry] %s: recipients: %v", sub.ID, err)
			continue
		}
		if len(recipients) == 0 {
			continue
		}
		n := packageExpiryNotification(sub, p.scopeLabel(ctx, sub), now, usable, threshold)
		for _, userID := range recipients {
			row := *n
			row.UserID = userID
			row.DedupeKey = packageExpiryKey(userID, sub, threshold)
			ok, err := p.notifications.Create(ctx, &row)
			if err != nil {
				// one failing row must not hold back every package after it
				logger.Warnf(ctx, "[PackageExpiry] %s for %s: %v", sub.ID, userID, err)
				continue
			}
			if ok {
				created++
			}
		}
	}
	return created, nil
}

// recipients: the owner of a personal package, the active admins of a Tổ
// chức; inactive accounts are skipped.
func (p *PackageExpiryNotifier) recipients(ctx context.Context, sub *types.UsageSubscription) ([]string, error) {
	var ids []string
	switch sub.ScopeType {
	case types.UsageScopeUser:
		ids = []string{sub.ScopeID}
	case types.UsageScopeTenant:
		tenantID, ok := parseTenantScope(sub.ScopeID)
		if !ok {
			return nil, fmt.Errorf("bad tenant scope %q", sub.ScopeID)
		}
		ms, err := p.members.ListByTenant(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			if m.Status == types.TenantMemberStatusActive && m.Role.IsTenantAdmin() {
				ids = append(ids, m.UserID)
			}
		}
	default:
		return nil, nil
	}
	if len(ids) == 0 {
		return nil, nil
	}
	users, err := p.users.GetUsersByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if u := users[id]; u != nil && u.IsActive && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func parseTenantScope(scopeID string) (uint64, bool) {
	var id uint64
	if _, err := fmt.Sscanf(scopeID, "%d", &id); err != nil || id == 0 {
		return 0, false
	}
	return id, true
}

// scopeLabel names a Tổ chức package's organization ("" for a personal one).
func (p *PackageExpiryNotifier) scopeLabel(ctx context.Context, sub *types.UsageSubscription) string {
	if sub.ScopeType != types.UsageScopeTenant || p.tenants == nil {
		return ""
	}
	id, ok := parseTenantScope(sub.ScopeID)
	if !ok {
		return ""
	}
	if t, err := p.tenants.GetTenantByID(ctx, id); err == nil && t != nil {
		return t.Name
	}
	return ""
}

// packageExpiryNotification builds the notice (without person and key).
// Title and body are the Vietnamese fallback; the web renders the payload
// in the reader's language.
func packageExpiryNotification(
	sub *types.UsageSubscription, orgName string, now time.Time, usable, threshold int,
) *types.UserNotification {
	planName := sub.PlanID
	if sub.Plan != nil && sub.Plan.Name != "" {
		planName = sub.Plan.Name
	}
	after := planNameAfterWord(planName, "gói")
	last := formatDateVN(types.LastUsableDayVN(*sub.EndsAt))
	owner := ""
	if orgName != "" {
		owner = " của Tổ chức " + orgName
	}
	kind := types.UserNotificationPackageExpiring
	var title, body string
	if threshold == 0 {
		kind = types.UserNotificationPackageExpired
		title = fmt.Sprintf("Gói %s%s đã hết hạn", after, owner)
		body = fmt.Sprintf("Gói đã hết hạn vào cuối ngày %s. Hãy gia hạn để tiếp tục sử dụng.", last)
	} else {
		when := fmt.Sprintf("còn %d ngày", usable)
		if usable <= 1 {
			when = "hôm nay là ngày cuối"
		}
		title = fmt.Sprintf("Gói %s%s sắp hết hạn (%s)", after, owner, when)
		body = fmt.Sprintf("Gói dùng được đến hết ngày %s. Hãy gia hạn để không bị gián đoạn.", last)
	}
	payload, _ := json.Marshal(types.UserNotificationPackageExpiryPayload{
		SubscriptionID: sub.ID, PlanID: sub.PlanID, PlanName: planName,
		ScopeType: sub.ScopeType, OrgName: orgName,
		EndsAt: *sub.EndsAt, DaysLeft: max(usable, 0),
	})
	tenantID, _ := parseTenantScope(sub.ScopeID)
	if sub.ScopeType != types.UsageScopeTenant {
		tenantID = 0
	}
	return &types.UserNotification{
		TenantID: tenantID, Kind: kind, Title: title, Body: body,
		Link: packageBillingPath(sub), Payload: types.JSON(payload), CreatedAt: now,
	}
}

// Start runs Run every interval (first run after a minute); stop ends the
// loop and waits for a run in progress.
func (p *PackageExpiryNotifier) Start(interval time.Duration) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-done:
				return
			case <-timer.C:
			}
			ctx, cancel := context.WithTimeout(context.Background(), packageExpiryRunTimeout)
			if count, err := p.Run(ctx); err != nil {
				logger.Warnf(ctx, "[PackageExpiry] notices: %v", err)
			} else if count > 0 {
				logger.Infof(ctx, "[PackageExpiry] %d notice(s) written", count)
			}
			cancel()
			timer.Reset(interval)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			wg.Wait()
		})
	}
}
