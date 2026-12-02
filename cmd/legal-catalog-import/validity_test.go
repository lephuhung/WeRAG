package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestValidityLogSplitsExpiredFromAdjusted(t *testing.T) {
	day := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }
	row := func(id, status string, issued string, eff, exp *time.Time) *types.LegalDocument {
		return &types.LegalDocument{ID: id, Source: "vbpl", DocumentNumber: id + "/2020/NĐ-CP", Title: "Quy định " + id,
			Status: status, IssuedOn: day(issued), EffectiveOn: eff, ExpiredOn: exp}
	}
	cat := []*types.LegalDocument{
		row("1", "Còn hiệu lực", "2020-01-01", day("2020-02-01"), nil),
		row("2", "Còn hiệu lực", "2021-01-01", day("2021-02-01"), nil),
		row("3", "Còn hiệu lực", "2022-01-01", day("2022-02-01"), nil),
		row("4", "Còn hiệu lực", "2023-01-01", nil, nil),
		row("5", "Hết hiệu lực toàn bộ", "2019-01-01", nil, day("2024-01-01")),
	}
	next := []*types.LegalDocument{
		row("1", "Hết hiệu lực toàn bộ", "2020-01-01", day("2020-02-01"), day("2026-12-01")), // expired
		row("2", "Hết hiệu lực một phần", "2021-01-01", day("2021-02-01"), nil),              // adjusted
		row("3", "Còn hiệu lực", "2022-01-01", day("2022-03-01"), nil),                       // date moved
		row("4", "", "2023-01-01", day("2023-02-01"), nil),                                   // date filled in: none
		row("5", "Hết hiệu lực toàn bộ", "2019-01-01", nil, day("2024-01-01")),               // unchanged
		row("new", "Còn hiệu lực", "2026-11-01", nil, nil),                                   // not catalogued
	}
	l := &validityLog{seen: map[string]bool{}}
	l.noteAll(next, cat)
	l.noteAll(next, cat) // noted once
	s := l.summary()
	require.Equal(t, 2, s["changed"])
	require.Equal(t, 1, s["expired"])
	expired := s["expired_items"].([]validityChange)
	require.Equal(t, "1", expired[0].ID)
	require.Equal(t, "Còn hiệu lực", expired[0].OldStatus)
	require.Equal(t, "2026-12-01", expired[0].ExpiredOn)
	changed := s["changed_items"].([]validityChange)
	require.Equal(t, []string{"3", "2"}, []string{changed[0].ID, changed[1].ID}, "newest issued first")
	require.Equal(t, "2022-02-01", changed[0].OldEffectiveOn)
	require.Equal(t, "2022-03-01", changed[0].EffectiveOn)
	require.Equal(t, "Hết hiệu lực một phần", changed[1].NewStatus)
}
