package types

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// vnAt is a Vietnam wall-clock instant.
func vnAt(y int, m time.Month, d, h int) time.Time {
	return time.Date(y, m, d, h, 0, 0, 0, usageLocation)
}

func requireCycle(t *testing.T, anchor, now time.Time, k int, start, end time.Time) {
	t.Helper()
	gotK, w := UsageCycleAt(anchor, now)
	require.Equal(t, k, gotK, "cycle index at %s", now)
	require.True(t, w.Start.Equal(start), "start %s, want %s", w.Start, start)
	require.True(t, w.End.Equal(end), "end %s, want %s", w.End, end)
}

// A package bought 26/11 10:00 runs one cycle to 27/12 00:00, the end
// billing gives a 1-month package; 1/12 starts no new quota.
func TestUsageCycleStartsOnThePurchaseDate(t *testing.T) {
	anchor := vnAt(2026, 11, 26, 10)
	b0, b1, b2 := vnAt(2026, 11, 26, 0), vnAt(2026, 12, 27, 0), vnAt(2027, 1, 27, 0)
	require.True(t, b1.Equal(SubscriptionEndVN(anchor, 1)))

	requireCycle(t, anchor, anchor, 0, b0, b1)
	requireCycle(t, anchor, vnAt(2026, 11, 30, 23), 0, b0, b1)
	requireCycle(t, anchor, vnAt(2026, 12, 1, 0), 0, b0, b1)
	requireCycle(t, anchor, b1.Add(-time.Nanosecond), 0, b0, b1)
	requireCycle(t, anchor, b1, 1, b1, b2)
	requireCycle(t, anchor, b2, 2, b2, vnAt(2027, 2, 27, 0))
	// a long-running package without an end keeps stepping
	requireCycle(t, anchor, vnAt(2028, 1, 30, 12), 14, vnAt(2028, 1, 27, 0), vnAt(2028, 2, 27, 0))
	// before the anchor's date: cycle 0
	requireCycle(t, anchor, vnAt(2026, 11, 20, 8), 0, b0, b1)
	requireCycle(t, anchor, vnAt(2026, 11, 26, 3), 0, b0, b1)

	// renewals chained from the stored end never pass the anchor's boundary
	require.True(t, SubscriptionEndVN(b1, 1).Equal(b2))
}

// Boundaries are stepped from the anchor with the day clamped, never
// chained: 31/1 → end of 28/2 → end of 31/3.
func TestUsageCycleClampsTheDay(t *testing.T) {
	anchor := vnAt(2027, 1, 31, 9)
	requireCycle(t, anchor, vnAt(2027, 2, 15, 0), 0, vnAt(2027, 1, 31, 0), vnAt(2027, 3, 1, 0))
	requireCycle(t, anchor, vnAt(2027, 3, 15, 0), 1, vnAt(2027, 3, 1, 0), vnAt(2027, 4, 1, 0))
	requireCycle(t, anchor, vnAt(2027, 4, 1, 0), 2, vnAt(2027, 4, 1, 0), vnAt(2027, 5, 1, 0))
	// chaining from a clamped end lands earlier, never later
	require.False(t, SubscriptionEndVN(SubscriptionEndVN(anchor, 1), 1).After(vnAt(2027, 4, 1, 0)))
}

func TestUsageCycleLeapDay(t *testing.T) {
	requireCycle(t, vnAt(2028, 1, 31, 9), vnAt(2028, 2, 29, 23), 0, vnAt(2028, 1, 31, 0), vnAt(2028, 3, 1, 0))
	leap := vnAt(2028, 2, 29, 9)
	requireCycle(t, leap, vnAt(2028, 3, 29, 12), 0, vnAt(2028, 2, 29, 0), vnAt(2028, 3, 30, 0))
	requireCycle(t, leap, vnAt(2029, 2, 28, 12), 11, vnAt(2029, 1, 30, 0), vnAt(2029, 3, 1, 0))
}

// A purchase at exactly 00:00 VN: boundary 0 is that instant.
func TestUsageCycleMidnightAnchor(t *testing.T) {
	anchor := vnAt(2026, 11, 26, 0)
	require.True(t, SubscriptionEndVN(anchor, 1).Equal(vnAt(2026, 12, 26, 0)))
	requireCycle(t, anchor, anchor, 0, anchor, vnAt(2026, 12, 26, 0))
	requireCycle(t, anchor, vnAt(2026, 12, 26, 0), 1, vnAt(2026, 12, 26, 0), vnAt(2027, 1, 26, 0))
}

func TestUsageWindowAt(t *testing.T) {
	now := vnAt(2026, 12, 3, 9)
	// no start: the calendar month
	w := (&UsageSubscription{}).UsageWindowAt(now)
	require.True(t, w.Start.Equal(vnAt(2026, 12, 1, 0)))
	require.True(t, w.End.Equal(vnAt(2027, 1, 1, 0)))
	var none *UsageSubscription
	require.Equal(t, w, none.UsageWindowAt(now))

	sub := &UsageSubscription{StartsAt: vnAt(2026, 11, 26, 10)}
	w = sub.UsageWindowAt(now)
	require.True(t, w.Start.Equal(vnAt(2026, 11, 26, 0)))
	require.True(t, w.End.Equal(vnAt(2026, 12, 27, 0)))

	// the anchor wins over the start
	anchor := vnAt(2026, 12, 2, 15)
	sub.CycleAnchor = &anchor
	w = sub.UsageWindowAt(now)
	require.True(t, w.Start.Equal(vnAt(2026, 12, 2, 0)))
	require.True(t, w.End.Equal(vnAt(2027, 1, 3, 0)))

	// a carry without its bound is no carry
	carry := vnAt(2026, 11, 20, 0)
	sub.CycleCarryFrom = &carry
	w = sub.UsageWindowAt(now)
	require.True(t, w.Start.Equal(vnAt(2026, 12, 2, 0)))

	// the carry holds until its bound, which is when the count changes next
	until := vnAt(2026, 12, 21, 0)
	sub.CycleCarryUntil = &until
	w = sub.UsageWindowAt(now)
	require.True(t, w.Start.Equal(carry))
	require.True(t, w.End.Equal(until))
	w = sub.UsageWindowAt(until)
	require.True(t, w.Start.Equal(vnAt(2026, 12, 2, 0)))
	require.True(t, w.End.Equal(vnAt(2027, 1, 3, 0)))
}

// A replacement carries the window start (carry-aware) until the end of
// the replaced subscription's current cycle, from its anchor alone.
func TestUsageCarryAt(t *testing.T) {
	carry, until := vnAt(2026, 10, 20, 0), vnAt(2026, 11, 15, 0)
	sub := &UsageSubscription{StartsAt: vnAt(2026, 11, 1, 10), CycleCarryFrom: &carry, CycleCarryUntil: &until}
	from, end := sub.UsageCarryAt(vnAt(2026, 11, 10, 9))
	require.True(t, from.Equal(carry))
	require.True(t, end.Equal(vnAt(2026, 12, 2, 0)), "not shortened by its own carry")
	from, end = sub.UsageCarryAt(vnAt(2026, 11, 20, 9))
	require.True(t, from.Equal(vnAt(2026, 11, 1, 0)))
	require.True(t, end.Equal(vnAt(2026, 12, 2, 0)))
}

func TestUsageDayAt(t *testing.T) {
	d := UsageDayAt(vnAt(2026, 12, 3, 0))
	require.True(t, d.Start.Equal(vnAt(2026, 12, 3, 0)))
	require.True(t, d.End.Equal(vnAt(2026, 12, 4, 0)))
}
