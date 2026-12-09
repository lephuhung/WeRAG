package xuphat

import (
	"math"
	"strings"
	"testing"
)

func fine(t *testing.T, in FineInput) *FineLevel {
	t.Helper()
	if in.Subject == "" {
		in.Subject = SubjectIndividual
	}
	f, err := CalculateFineLevel(in)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Điều 9 khoản 1 Nghị định 118/2021/NĐ-CP as amended by 68/2025/NĐ-CP:
// average; one net circumstance → open interval on its side; two or more
// → the bound.
func TestFineLevelFollowsTheRule(t *testing.T) {
	base := FineInput{Min: 4_000_000, Max: 6_000_000, SubjectFactor: 1}
	cases := []struct {
		mit, agg     int
		lower, upper float64
		fixed        bool
		net          int
	}{
		{0, 0, 5_000_000, 5_000_000, true, 0},
		{1, 1, 5_000_000, 5_000_000, true, 0},
		{1, 0, 4_000_000, 5_000_000, false, -1},
		{2, 0, 4_000_000, 4_000_000, true, -2},
		{3, 1, 4_000_000, 4_000_000, true, -2},
		{0, 1, 5_000_000, 6_000_000, false, 1},
		{2, 1, 4_000_000, 5_000_000, false, -1},
		{0, 2, 6_000_000, 6_000_000, true, 2},
		{1, 4, 6_000_000, 6_000_000, true, 3},
	}
	for _, c := range cases {
		in := base
		in.Mitigating, in.Aggravating = c.mit, c.agg
		f := fine(t, in)
		if f.Lower != c.lower || f.Upper != c.upper || f.Fixed != c.fixed || f.Net != c.net {
			t.Errorf("%d giảm nhẹ / %d tăng nặng: got [%v, %v] fixed %v net %d", c.mit, c.agg, f.Lower, f.Upper, f.Fixed, f.Net)
		}
		if f.Average != 5_000_000 {
			t.Errorf("average %v", f.Average)
		}
	}
}

func TestFineLevelSubjectFactor(t *testing.T) {
	// a frame written for individuals, applied to an organisation (factor from the decree)
	f := fine(t, FineInput{Min: 4_000_000, Max: 6_000_000, SubjectFactor: 2, Aggravating: 1, Subject: SubjectOrganisation})
	if f.FrameMin != 8_000_000 || f.FrameMax != 12_000_000 || f.Average != 10_000_000 || f.Lower != 10_000_000 || f.Upper != 12_000_000 {
		t.Errorf("%+v", f)
	}
	// a frame written for organisations, applied to an individual
	g := fine(t, FineInput{Min: 20_000_000, Max: 30_000_000, SubjectFactor: 0.5})
	if g.FrameMin != 10_000_000 || g.FrameMax != 15_000_000 || g.Average != 12_500_000 {
		t.Errorf("%+v", g)
	}
	if !strings.Contains(g.Render(), "Hệ số đối tượng: 0,5") {
		t.Error(g.Render())
	}
}

func TestFineLevelRejectsBadInput(t *testing.T) {
	for i, in := range []FineInput{
		{Min: 0, Max: 1, SubjectFactor: 1},
		{Min: 5, Max: 5, SubjectFactor: 1},
		{Min: 6, Max: 5, SubjectFactor: 1},
		{Min: 1, Max: 2e13, SubjectFactor: 1},
		{Min: 1, Max: 2, SubjectFactor: 0},
		{Min: 1, Max: 2, SubjectFactor: 11},
		{Min: math.NaN(), Max: 2, SubjectFactor: 1},
		{Min: 1, Max: math.Inf(1), SubjectFactor: 1},
		{Min: 1, Max: 2, SubjectFactor: math.NaN()},
		{Min: 1, Max: 2, SubjectFactor: 1, Mitigating: -1},
		{Min: 1, Max: 2, SubjectFactor: 1, Aggravating: 51},
		{Min: 1, Max: 2, SubjectFactor: 1, Subject: "ho_gia_dinh"},
	} {
		if in.Subject == "" {
			in.Subject = SubjectIndividual
		}
		if _, err := CalculateFineLevel(in); err == nil {
			t.Errorf("case %d (%+v): want an error", i, in)
		}
	}
}

func TestFineLevelRender(t *testing.T) {
	out := fine(t, FineInput{Min: 4_000_000, Max: 6_000_000, SubjectFactor: 1, Mitigating: 1}).Render()
	for _, want := range []string{
		"Khung theo nghị định: 4.000.000 đ – 6.000.000 đ",
		"Mức trung bình của khung: 5.000.000 đ",
		"Khoảng còn được chọn: trên 4.000.000 đ và dưới 5.000.000 đ",
		"Đọc kết quả: Còn 01 tình tiết giảm nhẹ",
		"Người có thẩm quyền còn phải xác định:",
		"quy định riêng cách xác định mức phạt",
		"Mức cụ thể trong khoảng trên",
		"Giả định:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q:\n%s", want, out)
		}
	}
	fixed := fine(t, FineInput{Min: 4_000_000, Max: 6_000_000, SubjectFactor: 1}).Render()
	if !strings.Contains(fixed, "Mức phạt theo nguyên tắc: 5.000.000 đ") || strings.Contains(fixed, "Mức cụ thể trong khoảng trên") {
		t.Error(fixed)
	}
}

func TestLatePayment(t *testing.T) {
	l, err := CalculateLatePayment(LateInput{Unpaid: 5_000_000, DailyRate: 0.05, Days: 20})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(l.PerDay-2_500) >= 1e-6 || math.Abs(l.Surcharge-50_000) >= 1e-6 || math.Abs(l.Total-5_050_000) >= 1e-6 {
		t.Errorf("%+v", l)
	}
	out := l.Render()
	for _, want := range []string{"Tiền chậm nộp: 50.000 đ", "Tỷ lệ mỗi ngày: 0,05%", "Tổng phải nộp (tiền phạt + chậm nộp): 5.050.000 đ",
		"Giả định:", "công cụ không đếm ngày", "cơ quan thu tiền phạt"} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q:\n%s", want, out)
		}
	}
	for i, in := range []LateInput{
		{Unpaid: 0, DailyRate: 0.05, Days: 1},
		{Unpaid: 2e13, DailyRate: 0.05, Days: 1},
		{Unpaid: 1, DailyRate: 0, Days: 1},
		{Unpaid: 1, DailyRate: 100, Days: 1},
		{Unpaid: 1, DailyRate: math.NaN(), Days: 1},
		{Unpaid: 1, DailyRate: 0.05, Days: 0},
		{Unpaid: 1, DailyRate: 0.05, Days: 3651},
	} {
		if _, err := CalculateLatePayment(in); err == nil {
			t.Errorf("case %d (%+v): want an error", i, in)
		}
	}
}

func TestFormulasRefuseFractionsAndMissing(t *testing.T) {
	f := FineFormulas()[FormulaCircumstance]
	if _, err := f(map[string]float64{"muc_toi_thieu": 1, "muc_toi_da": 2, "he_so_doi_tuong": 1,
		"so_tinh_tiet_giam_nhe": 1.5, "so_tinh_tiet_tang_nang": 0}); err == nil {
		t.Error("a fractional count must be refused")
	}
	if _, err := f(map[string]float64{"muc_toi_thieu": 1, "muc_toi_da": 2}); err == nil {
		t.Error("a missing input must be refused, never defaulted")
	}
	if _, err := LateFormulas()[FormulaLatePayment](map[string]float64{"so_tien_chua_nop": 1, "so_ngay_cham": 2}); err == nil {
		t.Error("the daily rate has no default")
	}
}

func TestFormatVND(t *testing.T) {
	for in, want := range map[float64]string{0: "0 đ", 2500: "2.500 đ", 5_050_000: "5.050.000 đ", 1234.6: "1.235 đ"} {
		if got := FormatVND(in); got != want {
			t.Errorf("FormatVND(%v) = %q, want %q", in, got, want)
		}
	}
}
