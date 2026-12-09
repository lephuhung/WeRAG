package hopdong

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fp(v float64) *float64 { return &v }

func TestPenaltyOverCap(t *testing.T) {
	p, err := CalculatePenalty(PenaltyInput{Value: 500_000_000, Rate: 12, Cap: fp(8), CapBasis: "Điều 301 Luật Thương mại 36/2005/QH11"})
	require.NoError(t, err)
	assert.InDelta(t, 60_000_000, p.Agreed, 1)
	assert.InDelta(t, 40_000_000, p.AtCap, 1)
	assert.InDelta(t, 40_000_000, p.Applicable, 1)
	assert.True(t, p.OverCap)
	out := p.Render()
	assert.Contains(t, out, "VƯỢT mức trần 8%")
	assert.Contains(t, out, "Giả định:")
	assert.Contains(t, out, "36/2005/QH11")
	assert.Contains(t, out, "40.000.000 đ")
}

func TestPenaltyUnderCapAndNoCap(t *testing.T) {
	p, err := CalculatePenalty(PenaltyInput{Value: 500_000_000, Rate: 5, Cap: fp(8), CapBasis: "x"})
	require.NoError(t, err)
	assert.False(t, p.OverCap)
	assert.InDelta(t, 25_000_000, p.Applicable, 1)

	p, err = CalculatePenalty(PenaltyInput{Value: 200_000_000, Rate: 15, NoCap: true})
	require.NoError(t, err)
	assert.InDelta(t, 30_000_000, p.Applicable, 1)
	assert.Contains(t, p.Render(), "không áp dụng trần")
}

func TestPenaltyPerDay(t *testing.T) {
	p, err := CalculatePenalty(PenaltyInput{Value: 300_000_000, Rate: 0.1, Days: fp(100), Cap: fp(8), CapBasis: "x"})
	require.NoError(t, err)
	assert.InDelta(t, 10, p.TotalRate, 1e-9)
	assert.InDelta(t, 30_000_000, p.Agreed, 1)
	assert.InDelta(t, 24_000_000, p.Applicable, 1)
	assert.True(t, p.OverCap)
}

func TestPenaltyRefusesMissingOrBadInputs(t *testing.T) {
	cases := map[string]PenaltyInput{
		"no cap choice":   {Value: 1e8, Rate: 5},
		"both cap and no": {Value: 1e8, Rate: 5, Cap: fp(8), CapBasis: "x", NoCap: true},
		"cap w/o basis":   {Value: 1e8, Rate: 5, Cap: fp(8)},
		"zero value":      {Value: 0, Rate: 5, NoCap: true},
		"NaN value":       {Value: math.NaN(), Rate: 5, NoCap: true},
		"inf rate":        {Value: 1e8, Rate: math.Inf(1), NoCap: true},
		"rate over 100":   {Value: 1e8, Rate: 120, NoCap: true},
		"huge value":      {Value: 1e16, Rate: 5, NoCap: true},
		"fractional days": {Value: 1e8, Rate: 0.1, Days: fp(2.5), NoCap: true},
		"cap zero":        {Value: 1e8, Rate: 5, Cap: fp(0), CapBasis: "x"},
	}
	for name, in := range cases {
		_, err := CalculatePenalty(in)
		assert.Error(t, err, name)
	}
}

func TestLateInterest(t *testing.T) {
	c, err := CalculateLateInterest(InterestInput{Amount: 200_000_000, Rate: 10, Days: 45, DayBasis: 365})
	require.NoError(t, err)
	assert.InDelta(t, 2_465_753.42, c.Interest, 0.01)
	assert.False(t, c.HasLimit)
	assert.Contains(t, c.Render(), "2.465.753 đ")

	c, err = CalculateLateInterest(InterestInput{Amount: 100_000_000, Rate: 24, Days: 30, DayBasis: 365,
		Limit: fp(20), LimitBasis: "khoản 1 Điều 468 Bộ luật Dân sự 91/2015/QH13"})
	require.NoError(t, err)
	assert.True(t, c.OverLimit)
	assert.InDelta(t, 1_972_602.74, c.Interest, 0.01)
	assert.InDelta(t, 1_643_835.62, c.AtLimit, 0.01)
	assert.InDelta(t, 328_767.12, c.Excess, 0.01)
	assert.InDelta(t, c.AtLimit, c.Applicable, 1e-6)
	out := c.Render()
	assert.Contains(t, out, "VƯỢT lãi suất giới hạn 20%/năm")
	assert.Contains(t, out, "không tính lãi trên lãi")

	c, err = CalculateLateInterest(InterestInput{Amount: 100_000_000, Rate: 10, Days: 30, DayBasis: 360, Limit: fp(20), LimitBasis: "x"})
	require.NoError(t, err)
	assert.False(t, c.OverLimit)
	assert.Zero(t, c.Excess)
	assert.InDelta(t, 833_333.33, c.Applicable, 0.01)
}

func TestLateInterestRefuses(t *testing.T) {
	cases := map[string]InterestInput{
		"day basis missing":  {Amount: 1e8, Rate: 10, Days: 30},
		"day basis 300":      {Amount: 1e8, Rate: 10, Days: 30, DayBasis: 300},
		"daily rate":         {Amount: 1e8, Rate: 0.05, Days: 30, DayBasis: 365},
		"rate 100":           {Amount: 1e8, Rate: 100, Days: 30, DayBasis: 365},
		"zero days":          {Amount: 1e8, Rate: 10, Days: 0, DayBasis: 365},
		"NaN amount":         {Amount: math.NaN(), Rate: 10, Days: 30, DayBasis: 365},
		"limit w/o basis":    {Amount: 1e8, Rate: 10, Days: 30, DayBasis: 365, Limit: fp(20)},
		"limit out of range": {Amount: 1e8, Rate: 10, Days: 30, DayBasis: 365, Limit: fp(-1), LimitBasis: "x"},
	}
	for name, in := range cases {
		_, err := CalculateLateInterest(in)
		assert.Error(t, err, name)
	}
	_, err := CalculateLateInterest(InterestInput{Amount: 1e8, Rate: 0.05, Days: 30, DayBasis: 365})
	assert.True(t, strings.Contains(err.Error(), "theo ngày"), err)
}

func TestFormulaMapsNeedEveryVariable(t *testing.T) {
	_, err := PenaltyFormulas()[FormulaPenaltyCap](map[string]float64{"gia_tri_vi_pham": 1e8, "ty_le_phat": 5})
	assert.ErrorContains(t, err, "muc_tran")
	_, err = InterestFormulas()[FormulaLateInterest](map[string]float64{"so_tien_cham_tra": 1e8, "lai_suat_nam": 10, "so_ngay_cham_tra": 3})
	assert.ErrorContains(t, err, "so_ngay_co_so_nam")
}

func TestFormatting(t *testing.T) {
	assert.Equal(t, "8%", FormatPercent(8))
	assert.Equal(t, "0,05%", FormatPercent(0.05))
	assert.Equal(t, "1.200.000.000 đ", FormatVND(1_200_000_000))
}
