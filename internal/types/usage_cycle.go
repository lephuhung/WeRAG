package types

import "time"

// Quota cycles (owner decision 09/12/2026): a package's "month" limits are
// counted per billing cycle starting on the purchase date, not per calendar
// month, so one paid month never holds two quotas.
//
// For an anchor A, boundary 0 is 00:00 Vietnam time of A's date and
// boundary k ≥ 1 is SubscriptionEndVN(A, k), always stepped from A (31/1 →
// end of 28/2 → end of 31/3). Cycle k is [boundary k, boundary k+1). A
// 1-month package bought 26/11 10:00 ends at 27/12 00:00 = boundary 1:
// exactly one cycle, and renewals chained from the stored end land on the
// later boundaries.
//
// A subscription that replaced a current paid one carries its quota window
// over (CycleCarryFrom) until the replaced one's current cycle would have
// ended (CycleCarryUntil): switching plans hands out no fresh quota, and
// the new plan's own cycle takes over at that boundary.
//
// Day limits stay on the Vietnam calendar day.

// UsageCycleWindow is the span a month limit is counted over: [Start, End).
// End is when the limit counts again.
type UsageCycleWindow struct {
	Start time.Time
	End   time.Time
}

// usageCycleBoundary is boundary k of anchor.
func usageCycleBoundary(anchor time.Time, k int) time.Time {
	if k <= 0 {
		return startOfDayVN(anchor)
	}
	return SubscriptionEndVN(anchor, k)
}

// UsageCycleAt is the cycle of anchor holding now and its index; cycle 0
// when now is before the anchor's date.
func UsageCycleAt(anchor, now time.Time) (int, UsageCycleWindow) {
	a, n := anchor.In(usageLocation), now.In(usageLocation)
	k := max((n.Year()-a.Year())*12+int(n.Month())-int(a.Month())-1, 0)
	for k > 0 && now.Before(usageCycleBoundary(anchor, k)) {
		k--
	}
	for !now.Before(usageCycleBoundary(anchor, k+1)) {
		k++
	}
	return k, UsageCycleWindow{Start: usageCycleBoundary(anchor, k), End: usageCycleBoundary(anchor, k+1)}
}

// UsageCalendarMonthAt is the Vietnam calendar month holding now: the
// window of a subscription without a start.
func UsageCalendarMonthAt(now time.Time) UsageCycleWindow {
	local := now.In(usageLocation)
	first := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, usageLocation)
	return UsageCycleWindow{Start: first.UTC(), End: first.AddDate(0, 1, 0).UTC()}
}

// UsageDayAt is the Vietnam calendar day holding now: the window of a day
// limit.
func UsageDayAt(now time.Time) UsageCycleWindow {
	start := startOfDayVN(now)
	return UsageCycleWindow{Start: start, End: start.Add(24 * time.Hour)}
}

// startOfDayVN returns 00:00 Vietnam time of t's Vietnamese date. In UTC.
func startOfDayVN(t time.Time) time.Time {
	local := t.In(usageLocation)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, usageLocation).UTC()
}

// UsageWindowAt is the span s's month limits are counted over at now: the
// cycle of CycleAnchor (StartsAt when unset) holding now, whose first one
// starts at 00:00 of the purchase date (day granularity: usage earlier that
// day counts). While a carry applies (now before CycleCarryUntil) the window
// starts at CycleCarryFrom and ends at the earlier of CycleCarryUntil and
// the cycle's end, when the count changes next. The calendar month for a
// subscription without a start.
func (s *UsageSubscription) UsageWindowAt(now time.Time) UsageCycleWindow {
	w := s.usageCycleWindowAt(now)
	if s != nil && s.CycleCarryFrom != nil && s.CycleCarryUntil != nil &&
		now.Before(*s.CycleCarryUntil) && s.CycleCarryFrom.Before(w.Start) {
		w.Start = *s.CycleCarryFrom
		if s.CycleCarryUntil.Before(w.End) {
			w.End = *s.CycleCarryUntil
		}
	}
	return w
}

// UsageCarryAt is what a subscription replacing s at now carries over: from
// the start of s's window, until the end of s's current cycle (from its
// anchor alone, not shortened by s's own carry).
func (s *UsageSubscription) UsageCarryAt(now time.Time) (from, until time.Time) {
	return s.UsageWindowAt(now).Start, s.usageCycleWindowAt(now).End
}

// usageCycleWindowAt is the cycle of s's anchor holding now, carry left out.
func (s *UsageSubscription) usageCycleWindowAt(now time.Time) UsageCycleWindow {
	if s == nil {
		return UsageCalendarMonthAt(now)
	}
	anchor := s.StartsAt
	if s.CycleAnchor != nil {
		anchor = *s.CycleAnchor
	}
	if anchor.IsZero() {
		return UsageCalendarMonthAt(now)
	}
	_, w := UsageCycleAt(anchor, now)
	return w
}
