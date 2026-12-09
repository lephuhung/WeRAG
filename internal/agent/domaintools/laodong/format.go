// Package laodong holds the fixed-formula calculations of the lao-dong-bhxh
// domain pack (docs/domain-pack-standard.md §4.1): overtime and night-work
// pay, severance and job-loss allowances, and monthly social, health and
// unemployment insurance contributions.
//
// Everything here is a pure function: no I/O, no network, no database, no
// files, and no default for any legal parameter (a rate, a cap, an
// allowance per year). The callers — the agent tools in
// internal/agent/tools — only parse the model's arguments and render the
// result. The package is independent of the other packs' packages.
package laodong

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// maxAmount bounds every amount in đồng: far above any wage, low enough
// that a misplaced exponent is refused instead of printed.
const maxAmount = 1e12

// FormatVND writes an amount rounded to the đồng with dots between
// thousands: 1200000 → "1.200.000 đ".
func FormatVND(amount float64) string {
	s := strconv.FormatFloat(math.Abs(amount), 'f', 0, 64)
	var b strings.Builder
	if amount < 0 && s != "0" {
		b.WriteByte('-')
	}
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	b.WriteString(" đ")
	return b.String()
}

// FormatNumber writes a count (hours, years, months) with a decimal comma
// and at most two decimals: 3.5 → "3,5".
func FormatNumber(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return strings.Replace(s, ".", ",", 1)
}

// FormatPercent writes a percentage given in percent: 1.5 → "1,5%".
func FormatPercent(percent float64) string { return FormatNumber(percent) + "%" }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// checkAmount accepts a finite amount in đồng within [min, maxAmount].
func checkAmount(label string, v float64, positive bool) error {
	switch {
	case !finite(v) || v < 0 || (positive && v == 0):
		if positive {
			return fmt.Errorf("%s phải là số đồng lớn hơn 0", label)
		}
		return fmt.Errorf("%s phải là số đồng không âm", label)
	case v > maxAmount:
		return fmt.Errorf("%s vượt giới hạn %s; kiểm tra lại đơn vị (đồng)", label, FormatVND(maxAmount))
	}
	return nil
}

// checkPercent accepts a rate written in PERCENT within [lo, hi]. lo keeps
// a fraction typed for a percent (0.08 for 8 %) out where the law's rates
// cannot be that small.
func checkPercent(label string, v, lo, hi float64) error {
	if !finite(v) || v < lo || v > hi {
		return fmt.Errorf("%s ghi theo PHẦN TRĂM, trong khoảng %s đến %s (ví dụ 8 cho 8%%); %v không hợp lệ",
			label, FormatNumber(lo), FormatNumber(hi), v)
	}
	return nil
}

// need returns the named inputs in order; a missing one is an error, never
// a default.
func need(in map[string]float64, names ...string) ([]float64, error) {
	out := make([]float64, len(names))
	for i, name := range names {
		v, ok := in[name]
		if !ok {
			return nil, errors.New("thiếu biến " + name)
		}
		out[i] = v
	}
	return out, nil
}
