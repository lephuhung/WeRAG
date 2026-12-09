package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// usageMeter implements interfaces.UsageMeter on top of usage_counters.
//
// Phase 1 of usage packages only observes: nothing here blocks a turn. The
// pre-flight checks of phase 2 will read the same counters.
type usageMeter struct {
	repo interfaces.UsageCounterRepository
	// payer tells a turn the person's own package pays inside an
	// organization (the usage guard); nil counts every organization turn in
	// the user scope. Linked after construction (LinkUsageMeterPayer).
	payer personalPackagePayer
	now   func() time.Time
	// retryDelays are the waits before each further attempt of a counter
	// write that failed; nil means one attempt (tests).
	retryDelays []time.Duration
	// goAsync runs the retries off the request path; nil runs them inline
	// (tests).
	goAsync func(func())
}

// usageAddRetryDelays: a question or OCR count has no later save that would
// count it again (message token usage does, see RecordMessageUsage), so a
// failed write is retried before it is given up. The write is one upsert
// statement: an attempt that failed cleanly added nothing. Only a connection
// lost after Postgres applied it but before the reply could count twice,
// which is accepted over losing the count.
var usageAddRetryDelays = []time.Duration{200 * time.Millisecond, time.Second}

// usageAddAttemptTimeout bounds each counter write, so a hung connection
// cannot hold the question that is being counted.
const usageAddAttemptTimeout = 5 * time.Second

// personalPackagePayer is the usage guard's PersonalPackagePays.
type personalPackagePayer interface {
	PersonalPackagePays(ctx context.Context, tenantID uint64, userID string) bool
}

// LinkUsageMeterPayer lets the meter count the turns a person's own package
// pays inside an organization in the guest scope, where the guard checks
// that package. Both come from the container; the guard does not depend on
// the meter, so the link is made once both exist.
func LinkUsageMeterPayer(meter interfaces.UsageMeter, guard interfaces.UsageGuard) {
	m, ok := meter.(*usageMeter)
	if !ok {
		return
	}
	if p, ok := guard.(personalPackagePayer); ok {
		m.payer = p
	}
}

// NewUsageMeter creates the meter.
func NewUsageMeter(repo interfaces.UsageCounterRepository) interfaces.UsageMeter {
	return &usageMeter{
		repo: repo, now: time.Now, retryDelays: usageAddRetryDelays,
		goAsync: func(f func()) { go f() },
	}
}

// usageScopes lists the counters of tenantID and userID: always the
// workspace, plus the person when userID is a real account (the IM and API
// paths run as synthetic system-<tenant> users, which only the workspace
// scope sees). In the public portal, and when the person's own package pays
// inside an organization (personal, see personalPaid), the person is
// counted under the guest scope instead (one package, one budget; see
// personCounterScope). Summary reads these rows as they are;
// buildUsageIncrements moves a SuperAdmin's writes (superAdminTurn) and a
// personal-paid turn's off the workspace row.
func usageScopes(ctx context.Context, tenantID uint64, userID string, personal bool) [][2]string {
	scopes := make([][2]string, 0, 2)
	if tenantID != 0 {
		scopes = append(scopes, [2]string{types.UsageScopeTenant, types.UsageTenantScopeID(tenantID)})
	}
	if userID != "" && !types.IsSyntheticUserID(userID) {
		scopes = append(scopes, [2]string{personCounterScope(ctx, tenantID, personal), userID})
	}
	return scopes
}

// personCounterScope is the scope a person's counters live in for a turn
// of tenantID: "guest" in the public portal and when their own package
// pays inside an organization (personal), "user" everywhere else.
func personCounterScope(ctx context.Context, tenantID uint64, personal bool) string {
	if personal || portalTenant(ctx, tenantID) {
		return types.UsageScopeGuest
	}
	return types.UsageScopeUser
}

// personalPaid reports whether the person's own package pays this turn
// inside organization tenantID (usageGuard.PersonalPackagePays); never in
// the portal, which counts the person in the guest scope by itself. The
// lookup ignores a cancelled request: the count must not be lost to a
// client that went away mid-turn.
func personalPaid(ctx context.Context, tenantID uint64, userID string, payer personalPackagePayer) bool {
	if payer == nil || tenantID == 0 || userID == "" || types.IsSyntheticUserID(userID) || portalTenant(ctx, tenantID) {
		return false
	}
	return payer.PersonalPackagePays(context.WithoutCancel(ctx), tenantID, userID)
}

// buildUsageIncrements expands metric deltas over every scope and period.
// A real person's turn also counts toward their rows inside the
// organization (scope "member", see usageMemberScopeID). A turn of a known
// session also counts toward that session's lifetime counters (scope
// "session", period "all"), which only the per-session caps read. A
// SuperAdmin's turn goes to the "system-admin" tenant row instead of the
// organization's, with no member rows (superAdminTurn); so does a turn the
// person's own package paid inside an organization, to the "personal" row
// (personalPaid), with their person row in the guest scope.
func buildUsageIncrements(
	ctx context.Context, tenantID uint64, userID, sessionID string, at time.Time, deltas map[string]int64,
	payer personalPackagePayer,
) []types.UsageIncrement {
	keys := types.UsagePeriodKeysAt(at)
	personal := personalPaid(ctx, tenantID, userID, payer)
	scopes := usageScopes(ctx, tenantID, userID, personal)
	memberID := usageMemberScopeID(ctx, tenantID, userID)
	// Turns the organization's package did not pay stay off its counters
	// (its pool limit, usage page and member report): a SuperAdmin's go to
	// the "system-admin" row, those a person's own package paid to the
	// "personal" row, so platform totals stay whole. A SuperAdmin is never
	// personal-paid (PersonalPackagePays), and is checked first all the same.
	offTenant := ""
	switch {
	case superAdminTurn(ctx, tenantID, userID):
		offTenant = types.UsageSystemAdminTenantScopeID
	case personal:
		offTenant = types.UsagePersonalPaidTenantScopeID
	}
	if offTenant != "" {
		for i, scope := range scopes {
			if scope[0] == types.UsageScopeTenant {
				scopes[i][1] = offTenant
			}
		}
		memberID = ""
	}
	out := make([]types.UsageIncrement, 0, (len(scopes)*2+3)*len(deltas))
	for metric, delta := range deltas {
		if delta <= 0 {
			continue
		}
		for _, scope := range scopes {
			for _, period := range []string{keys.Day, keys.Month} {
				out = append(out, types.UsageIncrement{
					ScopeType: scope[0], ScopeID: scope[1], Metric: metric, PeriodKey: period, Delta: delta,
				})
			}
		}
		if memberID != "" {
			for _, period := range []string{keys.Day, keys.Month} {
				out = append(out, types.UsageIncrement{
					ScopeType: types.UsageScopeMember, ScopeID: memberID, Metric: metric,
					PeriodKey: period, Delta: delta,
				})
			}
		}
		if sessionID != "" {
			out = append(out, types.UsageIncrement{
				ScopeType: types.UsageScopeSession, ScopeID: sessionID, Metric: metric,
				PeriodKey: types.UsagePeriodAll, Delta: delta,
			})
		}
	}
	return out
}

// superAdminTurn reports whether a turn of tenantID is a SuperAdmin's: a real
// account with the SystemAdmin flag. The guard exempts such a turn from the
// organization's package (CheckTurn, CheckMCPCall), so it must not drain the
// organization's pool either: its tenant-scope counts go to the
// types.UsageSystemAdminTenantScopeID row and it writes no member rows (the
// member report reconciles them against the organization's row). Person and
// session counters are unchanged. A synthetic system-<n> user is no account
// and stays on the organization.
func superAdminTurn(ctx context.Context, tenantID uint64, userID string) bool {
	return tenantID != 0 && userID != "" && !types.IsSyntheticUserID(userID) &&
		types.IsSystemAdminFromContext(ctx)
}

// usageMemberScopeID is the "member" counter a turn also lands in: the
// person inside this organization (types.UsageScopeMember), day and month
// rows, read by the member report alone. Machine principals have none (they stay
// in the organization total), and neither do the public portal's Guests,
// who are no members of it.
func usageMemberScopeID(ctx context.Context, tenantID uint64, userID string) string {
	if tenantID == 0 || userID == "" || types.IsSyntheticUserID(userID) || portalTenant(ctx, tenantID) {
		return ""
	}
	return types.UsageMemberScopeID(tenantID, userID)
}

func (m *usageMeter) add(ctx context.Context, increments []types.UsageIncrement) {
	if len(increments) == 0 {
		return
	}
	// The turn is over or persisting; a client disconnect must not lose the count.
	writeCtx := context.WithoutCancel(ctx)
	err := m.addOnce(writeCtx, increments)
	if err == nil {
		return
	}
	if len(m.retryDelays) == 0 {
		m.logLost(ctx, increments, 1, err)
		return
	}
	logger.Warnf(ctx, "usage meter: adding %d counters failed, retrying in the background: %v",
		len(increments), err)
	// The first attempt runs on the caller's path (RecordQuestion sits before
	// the answer stream opens); the retries must not delay the question.
	retry := func() {
		var err error
		defer func() {
			if r := recover(); r != nil {
				m.logLost(writeCtx, increments, 0, fmt.Errorf("retry panicked: %v", r))
			}
		}()
		for _, delay := range m.retryDelays {
			time.Sleep(delay)
			if err = m.addOnce(writeCtx, increments); err == nil {
				return
			}
		}
		m.logLost(writeCtx, increments, len(m.retryDelays)+1, err)
	}
	if m.goAsync != nil {
		m.goAsync(retry)
		return
	}
	retry()
}

func (m *usageMeter) addOnce(ctx context.Context, increments []types.UsageIncrement) error {
	attemptCtx, cancel := context.WithTimeout(ctx, usageAddAttemptTimeout)
	defer cancel()
	return m.repo.Add(attemptCtx, increments)
}

// logLost reports counters lost from the quota, each one listed so an
// operator can add it back.
func (m *usageMeter) logLost(ctx context.Context, increments []types.UsageIncrement, attempts int, err error) {
	logger.Errorf(ctx, "usage meter: LOST %d counters after %d attempts: %v; counters=%s",
		len(increments), attempts, err, describeUsageIncrements(increments))
}

// describeUsageIncrements renders counters as scope/id/metric/period+delta
// for the lost-count log line.
func describeUsageIncrements(increments []types.UsageIncrement) string {
	var b strings.Builder
	for i, inc := range increments {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s/%s/%s/%s+%d", inc.ScopeType, inc.ScopeID, inc.Metric, inc.PeriodKey, inc.Delta)
	}
	return b.String()
}

func (m *usageMeter) RecordQuestion(ctx context.Context, tenantID uint64, userID, sessionID string) {
	m.add(ctx, buildUsageIncrements(ctx, tenantID, userID, sessionID, m.now(), map[string]int64{
		types.UsageMetricQuestions: 1,
	}, m.payer))
}

func (m *usageMeter) RecordMessageUsage(ctx context.Context, msg *types.Message) {
	if msg == nil || msg.ID == "" || msg.Role != "assistant" || msg.Usage == nil {
		return
	}
	u := msg.Usage
	total := u.TotalTokens
	if total <= 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	if total <= 0 {
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	userID, _ := types.UserIDFromContext(ctx)
	deltas := map[string]int64{
		types.UsageMetricTokens:           int64(total),
		types.UsageMetricPromptTokens:     int64(u.PromptTokens),
		types.UsageMetricCompletionTokens: int64(u.CompletionTokens),
		// A provider that reports no cache figures leaves both at zero, and
		// a zero delta adds no row: "no cache_read_tokens counter" then
		// means "this provider tells us nothing", not "nothing was cached".
		types.UsageMetricCacheReadTokens: int64(u.CacheReadTokens),
		types.UsageMetricCacheMissTokens: int64(u.CacheMissTokens),
		// Priced when the model was called (models/chat stamps it, see
		// models/pricing); an unpriced model contributes tokens but no money.
		types.UsageMetricCostMicroVND: u.CostMicroVND,
	}
	increments := buildUsageIncrements(ctx, tenantID, userID, msg.SessionID, m.now(), deltas, m.payer)
	// The mark and the counters commit together: a failure leaves the
	// message uncounted for the next save to count. A client disconnect
	// must not lose the count.
	if _, err := m.repo.AddMessageUsage(context.WithoutCancel(ctx), msg.ID, increments); err != nil {
		logger.Warnf(ctx, "usage meter: counting message %s failed: %v", msg.ID, err)
	}
}

func (m *usageMeter) RecordOCRUsage(
	ctx context.Context, tenantID uint64, userID, sessionID string, pages int, usage types.VLMUsage,
) {
	total := usage.Total()
	if total <= 0 && pages <= 0 {
		return
	}
	m.add(context.WithoutCancel(ctx), buildUsageIncrements(ctx, tenantID, userID, sessionID, m.now(), map[string]int64{
		types.UsageMetricTokens:           int64(total),
		types.UsageMetricPromptTokens:     int64(usage.PromptTokens),
		types.UsageMetricCompletionTokens: int64(usage.CompletionTokens),
		types.UsageMetricOCRTokens:        int64(total),
		types.UsageMetricOCRPages:         int64(pages),
	}, m.payer))
}

func (m *usageMeter) ResetSession(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	if err := m.repo.DeleteScope(context.WithoutCancel(ctx), types.UsageScopeSession, sessionID); err != nil {
		logger.Warnf(ctx, "usage meter: failed to reset session %s counters: %v", sessionID, err)
	}
}

func (m *usageMeter) scopeSummary(ctx context.Context, scopeType, scopeID string, keys types.UsagePeriodKeys) (*types.UsageScopeSummary, error) {
	rows, err := m.repo.Get(ctx, scopeType, scopeID, []string{keys.Day, keys.Month})
	if err != nil {
		return nil, err
	}
	summary := &types.UsageScopeSummary{
		ScopeType: scopeType,
		ScopeID:   scopeID,
		Today:     types.UsagePeriodTotals{PeriodKey: keys.Day},
		Month:     types.UsagePeriodTotals{PeriodKey: keys.Month},
	}
	for _, row := range rows {
		switch row.PeriodKey {
		case keys.Day:
			summary.Today.AddMetric(row.Metric, row.Value)
		case keys.Month:
			summary.Month.AddMetric(row.Metric, row.Value)
		}
	}
	return summary, nil
}

func (m *usageMeter) Summary(ctx context.Context, tenantID uint64, userID string) (*types.UsageSummary, error) {
	keys := types.UsagePeriodKeysAt(m.now())
	out := &types.UsageSummary{Timezone: types.UsageTimezone}
	portal := portalTenant(ctx, tenantID)
	for _, scope := range usageScopes(ctx, tenantID, userID, personalPaid(ctx, tenantID, userID, m.payer)) {
		// the portal's counters add up every Guest: not this caller's to see
		if portal && scope[0] == types.UsageScopeTenant {
			continue
		}
		s, err := m.scopeSummary(ctx, scope[0], scope[1], keys)
		if err != nil {
			return nil, err
		}
		if scope[0] == types.UsageScopeTenant {
			out.Tenant = s
		} else {
			out.User = s
		}
	}
	return out, nil
}

func (m *usageMeter) PlatformTotals(ctx context.Context) (*types.UsageStats, error) {
	keys := types.UsagePeriodKeysAt(m.now())
	out := &types.UsageStats{
		Timezone: types.UsageTimezone,
		Today:    types.UsagePeriodTotals{PeriodKey: keys.Day},
		Month:    types.UsagePeriodTotals{PeriodKey: keys.Month},
	}
	for _, period := range []struct {
		key    string
		totals *types.UsagePeriodTotals
	}{{keys.Day, &out.Today}, {keys.Month, &out.Month}} {
		rows, err := m.repo.SumByPeriod(ctx, types.UsageScopeTenant, period.key)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			period.totals.AddMetric(row.Metric, row.Value)
		}
	}
	return out, nil
}
