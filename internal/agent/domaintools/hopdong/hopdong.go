// Package hopdong holds the fixed-formula calculations of the
// hop-dong-dan-su-thuong-mai domain pack (docs/domain-pack-standard.md
// §4.1): the contract penalty (phạt vi phạm) and the interest on a late
// payment (lãi chậm trả).
//
// Everything here is a pure function: no I/O, no network, no database, no
// files, and no default for any legal parameter. The agreed rate comes from
// the contract (the user); a statutory cap, an interest-rate limit and the
// day-count basis are inputs the caller looked up or asked for — never
// assumed here. The agent tools in internal/agent/tools only parse the
// model's arguments and render the result.
package hopdong

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Upper bound on amounts: far above any small-business contract, low enough
// that a misplaced exponent is refused instead of printed as a 25-digit
// number.
const maxAmount = 1e15

// maxDays bounds a count of days (a century).
const maxDays = 36500

// FormatVND writes an amount rounded to the đồng with dots between
// thousands: 1200000000 → "1.200.000.000 đ".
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

// FormatPercent writes a percentage (already in percent) with a decimal
// comma and up to four decimals, trailing zeros dropped: 8 → "8%",
// 0.05 → "0,05%".
func FormatPercent(percent float64) string {
	s := strconv.FormatFloat(percent, 'f', 4, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return strings.Replace(s, ".", ",", 1) + "%"
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func checkAmount(label string, v float64) error {
	switch {
	case !finite(v) || v <= 0:
		return fmt.Errorf("%s phải lớn hơn 0 (đơn vị đồng)", label)
	case v > maxAmount:
		return fmt.Errorf("%s vượt giới hạn %s; kiểm tra lại đơn vị (đồng)", label, FormatVND(maxAmount))
	}
	return nil
}

// checkPercent accepts a rate in PERCENT, 0 < x ≤ 100.
func checkPercent(label string, v float64) error {
	if !finite(v) || v <= 0 || v > 100 {
		return fmt.Errorf("%s ghi theo PHẦN TRĂM, lớn hơn 0 và không quá 100 (ví dụ 8 cho 8%%)", label)
	}
	return nil
}

func checkDays(label string, v float64) error {
	if !finite(v) || v < 1 || v > maxDays || v != math.Trunc(v) {
		return fmt.Errorf("%s phải là số nguyên ngày, từ 1 đến %d", label, maxDays)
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
			return nil, fmt.Errorf("thiếu biến %s", name)
		}
		out[i] = v
	}
	return out, nil
}
