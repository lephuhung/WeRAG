package main

import (
	"sort"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/types"
)

// The validity changes of one import, recorded in the run (summary
// "validity") for the nightly sync report: which catalogued vbpl documents
// changed status (or an effective / expiry date they already had), split
// into those that became fully expired and the other adjustments. The run
// keeps every count and the first validityItemsMax of each list (newest
// issued first); a portal relabelling thousands of rows stays a count.

// validityItemsMax bounds each list kept in the run.
const validityItemsMax = 200

// validityChange is one document whose validity changed.
type validityChange = types.LegalSyncValidityChange

type validityLog struct {
	changed, expired []validityChange
	seen             map[string]bool
}

// validity is this import's log.
var validity = &validityLog{seen: map[string]bool{}}

func validityDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2006-01-02")
}

// isFullyExpired: the status of a document no provision of which is in force.
func isFullyExpired(status string) bool {
	return strings.HasPrefix(strings.TrimSpace(status), service.LegalExpiredStatusPrefix)
}

// note records the change from cur (the catalogued row) to next (what the
// import writes), if its validity changes: a new non-empty status, or an
// effective / expiry date replacing another one (a date filled in for the
// first time is no change of validity).
func (l *validityLog) note(cur, next *types.LegalDocument) {
	if cur == nil || next == nil || l.seen[cur.ID] {
		return
	}
	oldStatus, newStatus := strings.TrimSpace(cur.Status), strings.TrimSpace(next.Status)
	statusChanged := newStatus != "" && newStatus != oldStatus
	moved := func(have, in *time.Time) bool {
		return have != nil && in != nil && validityDay(have) != validityDay(in)
	}
	if !statusChanged && !moved(cur.EffectiveOn, next.EffectiveOn) && !moved(cur.ExpiredOn, next.ExpiredOn) {
		return
	}
	if newStatus == "" {
		newStatus = oldStatus
	}
	pick := func(a, b string) string {
		if strings.TrimSpace(a) != "" {
			return strings.TrimSpace(a)
		}
		return strings.TrimSpace(b)
	}
	issued := next.IssuedOn
	if issued == nil {
		issued = cur.IssuedOn
	}
	c := validityChange{
		ID: cur.ID, DocumentNumber: pick(next.DocumentNumber, cur.DocumentNumber), Title: pick(next.Title, cur.Title),
		DocType: pick(next.DocType, cur.DocType), IssuedOn: validityDay(issued),
		OldStatus: oldStatus, NewStatus: newStatus,
		OldEffectiveOn: validityDay(cur.EffectiveOn), EffectiveOn: validityDay(next.EffectiveOn),
		OldExpiredOn: validityDay(cur.ExpiredOn), ExpiredOn: validityDay(next.ExpiredOn),
	}
	if c.EffectiveOn == "" {
		c.EffectiveOn = c.OldEffectiveOn
	}
	if c.ExpiredOn == "" {
		c.ExpiredOn = c.OldExpiredOn
	}
	l.seen[cur.ID] = true
	if isFullyExpired(newStatus) && !isFullyExpired(oldStatus) {
		l.expired = append(l.expired, c)
	} else {
		l.changed = append(l.changed, c)
	}
}

// noteAll records the changes of the rows the import upserts.
func (l *validityLog) noteAll(next []*types.LegalDocument, catalogued []*types.LegalDocument) {
	byID := make(map[string]*types.LegalDocument, len(catalogued))
	for _, c := range catalogued {
		if c.Source == types.LegalDocumentSourceVBPL {
			byID[c.ID] = c
		}
	}
	for _, d := range next {
		l.note(byID[d.ID], d)
	}
}

// summary is the run's "validity" entry.
func (l *validityLog) summary() map[string]any {
	head := func(list []validityChange) []validityChange {
		sorted := append([]validityChange(nil), list...)
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].IssuedOn != sorted[j].IssuedOn {
				return sorted[i].IssuedOn > sorted[j].IssuedOn
			}
			return sorted[i].ID < sorted[j].ID
		})
		if len(sorted) > validityItemsMax {
			sorted = sorted[:validityItemsMax]
		}
		return sorted
	}
	return map[string]any{
		"changed":       len(l.changed),
		"expired":       len(l.expired),
		"changed_items": head(l.changed),
		"expired_items": head(l.expired),
	}
}
