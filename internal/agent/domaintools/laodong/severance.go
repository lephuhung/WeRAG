package laodong

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// ToolSeveranceAllowance is the agent tool that runs the severance formulas.
const ToolSeveranceAllowance = "calculate_severance_allowance"

// Severance formula ids, as written in formulas.yaml.
const (
	FormulaAllowanceYears = "thoi_gian_tinh_tro_cap"
	FormulaSeverance      = "tro_cap_thoi_viec"
	FormulaJobLoss        = "tro_cap_mat_viec_lam"
)

// Allowance kinds.
const (
	AllowanceSeverance = "thoi_viec"    // Bộ luật Lao động Điều 46
	AllowanceJobLoss   = "mat_viec_lam" // Bộ luật Lao động Điều 47
)

// maxMonths bounds the month counts (a hundred years).
const maxMonths = 1200

// SeveranceInput are the figures of one allowance. The months and the
// average wage come from the user; the months of wage per year and the
// job-loss minimum come from the documents found in the knowledge base.
type SeveranceInput struct {
	// Kind is AllowanceSeverance or AllowanceJobLoss.
	Kind string
	// TotalMonths is the total time actually worked for the employer, in
	// whole months (tong_thoi_gian_lam_viec_thang).
	TotalMonths float64
	// InsuredMonths is the time the employee took part in unemployment
	// insurance (thoi_gian_tham_gia_bhtn_thang), whole months.
	InsuredMonths float64
	// PaidMonths is the time already covered by a severance or job-loss
	// allowance the employer paid (thoi_gian_da_chi_tra_thang).
	PaidMonths float64
	// AverageWage is the average monthly wage under the contract of the
	// months before leaving, đồng (tien_luong_binh_quan).
	AverageWage float64
	// MonthsPerYear is the allowance per year of work, in months of wage
	// (muc_huong_moi_nam).
	MonthsPerYear float64
	// MinimumMonths is the job-loss allowance floor in months of wage
	// (so_thang_luong_toi_thieu); required for AllowanceJobLoss only.
	MinimumMonths *float64
}

// Severance is the result.
type Severance struct {
	In           SeveranceInput
	Months       float64 // so_thang_tinh_tro_cap (before rounding to half years)
	Years        float64 // so_nam_tinh_tro_cap (after rounding)
	ByYears      float64 // years × months per year × wage
	Amount       float64 // tro_cap
	FloorApplied bool    // job-loss minimum used
	Assumptions  []string
}

// AllowanceYears turns the months that count into years: whole years, an
// odd remainder up to half a year counts as half a year, more than half a
// year as one year (Nghị định 145/2020/NĐ-CP Điều 8 khoản 3 điểm c).
func AllowanceYears(months float64) float64 {
	years := math.Floor(months / 12)
	switch rest := months - years*12; {
	case rest == 0:
		return years
	case rest <= 6:
		return years + 0.5
	default:
		return years + 1
	}
}

// CalculateSeverance computes a severance or job-loss allowance.
func CalculateSeverance(in SeveranceInput) (*Severance, error) {
	if in.Kind != AllowanceSeverance && in.Kind != AllowanceJobLoss {
		return nil, errors.New("loai_tro_cap phải là thoi_viec hoặc mat_viec_lam")
	}
	for _, m := range []struct {
		label string
		v     float64
	}{{"Tổng thời gian làm việc thực tế", in.TotalMonths}, {"Thời gian đã tham gia bảo hiểm thất nghiệp", in.InsuredMonths},
		{"Thời gian đã được chi trả trợ cấp", in.PaidMonths}} {
		if !finite(m.v) || m.v < 0 || m.v > maxMonths || m.v != math.Trunc(m.v) {
			return nil, fmt.Errorf("%s ghi bằng số tháng nguyên, không âm, không quá %d", m.label, maxMonths)
		}
	}
	if in.InsuredMonths+in.PaidMonths > in.TotalMonths {
		return nil, errors.New("Thời gian đã tham gia bảo hiểm thất nghiệp cộng thời gian đã được chi trả không thể lớn hơn tổng thời gian làm việc cho người sử dụng lao động này; kiểm tra lại (chỉ tính thời gian tham gia BHTN khi làm việc cho chính người sử dụng lao động này)")
	}
	if err := checkAmount("Tiền lương bình quân", in.AverageWage, true); err != nil {
		return nil, err
	}
	if !finite(in.MonthsPerYear) || in.MonthsPerYear <= 0 || in.MonthsPerYear > 12 {
		return nil, errors.New("Mức hưởng mỗi năm làm việc ghi bằng số tháng lương, lớn hơn 0 và không quá 12 (ví dụ 0.5 cho nửa tháng lương)")
	}
	if in.Kind == AllowanceJobLoss {
		if in.MinimumMonths == nil {
			return nil, errors.New("Trợ cấp mất việc làm cần so_thang_luong_toi_thieu (mức tối thiểu tính bằng số tháng lương) tra trong kho tri thức")
		}
		if m := *in.MinimumMonths; !finite(m) || m <= 0 || m > 24 {
			return nil, errors.New("Số tháng lương tối thiểu phải lớn hơn 0 và không quá 24")
		}
	} else if in.MinimumMonths != nil {
		return nil, errors.New("so_thang_luong_toi_thieu chỉ dùng cho trợ cấp mất việc làm")
	}

	out := &Severance{In: in}
	out.Months = in.TotalMonths - in.InsuredMonths - in.PaidMonths
	out.Years = AllowanceYears(out.Months)
	out.ByYears = out.Years * in.MonthsPerYear * in.AverageWage
	out.Amount = out.ByYears
	if in.Kind == AllowanceJobLoss {
		if floor := *in.MinimumMonths * in.AverageWage; floor > out.Amount {
			out.Amount, out.FloorApplied = floor, true
		}
	}

	name := "trợ cấp thôi việc"
	if in.Kind == AllowanceJobLoss {
		name = "trợ cấp mất việc làm"
	}
	a := []string{
		"Tổng thời gian làm việc thực tế " + FormatNumber(in.TotalMonths) + " tháng, thời gian đã tham gia BHTN " + FormatNumber(in.InsuredMonths) +
			" tháng, thời gian đã được chi trả trợ cấp " + FormatNumber(in.PaidMonths) + " tháng là số người hỏi cung cấp, chưa được kiểm tra (thời gian tham gia BHTN đối chiếu sổ BHXH).",
		"Tiền lương bình quân " + FormatVND(in.AverageWage) + " là tiền lương theo hợp đồng lao động bình quân của các tháng liền kề trước khi nghỉ theo quy định (người hỏi cung cấp).",
		"Mức hưởng " + FormatNumber(in.MonthsPerYear) + " tháng lương cho mỗi năm làm việc là mức tra trong văn bản cho " + name + ".",
	}
	if in.Kind == AllowanceJobLoss {
		a = append(a, "Mức tối thiểu "+FormatNumber(*in.MinimumMonths)+" tháng lương tra trong văn bản.")
	}
	a = append(a,
		"Đổi tháng ra năm: mỗi 12 tháng là một năm; tháng lẻ không quá 6 tháng tính nửa năm, trên 6 tháng tính một năm.",
		"Công cụ không xét điều kiện được hưởng (làm việc thường xuyên từ đủ 12 tháng, lý do chấm dứt hợp đồng, trường hợp đủ điều kiện hưởng lương hưu hoặc tự ý bỏ việc): phải kiểm tra theo Điều 46, 47 Bộ luật Lao động và Điều 8 Nghị định 145/2020/NĐ-CP.",
	)
	out.Assumptions = a
	return out, nil
}

// Render is the report the model reads and the answer block.
func (s *Severance) Render() string {
	in := s.In
	var b strings.Builder
	title := "Trợ cấp thôi việc"
	if in.Kind == AllowanceJobLoss {
		title = "Trợ cấp mất việc làm"
	}
	b.WriteString(title + "\n")
	row := func(k, v string) { fmt.Fprintf(&b, "- %s: %s\n", k, v) }
	row("Thời gian tính trợ cấp ("+FormatNumber(in.TotalMonths)+" − "+FormatNumber(in.InsuredMonths)+" − "+FormatNumber(in.PaidMonths)+" tháng)", FormatNumber(s.Months)+" tháng")
	row("Số năm tính trợ cấp (sau khi làm tròn theo nửa năm)", FormatNumber(s.Years)+" năm")
	row("Tiền lương bình quân", FormatVND(in.AverageWage))
	row("Theo số năm ("+FormatNumber(s.Years)+" năm × "+FormatNumber(in.MonthsPerYear)+" tháng lương × tiền lương bình quân)", FormatVND(s.ByYears))
	if in.Kind == AllowanceJobLoss {
		row("Mức tối thiểu ("+FormatNumber(*in.MinimumMonths)+" tháng lương)", FormatVND(*in.MinimumMonths*in.AverageWage))
	}
	row(title, FormatVND(s.Amount))
	fmt.Fprintf(&b, "\nĐọc kết quả: %s\n", s.Reading())
	b.WriteString("\nGiả định:\n")
	for _, a := range s.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}

// Reading states the result in words.
func (s *Severance) Reading() string {
	switch {
	case s.FloorApplied:
		return "số tiền theo số năm thấp hơn mức tối thiểu, nên trợ cấp mất việc làm lấy bằng mức tối thiểu."
	case s.Months == 0:
		return "toàn bộ thời gian làm việc đã tham gia bảo hiểm thất nghiệp hoặc đã được chi trả trợ cấp, nên không còn thời gian tính trợ cấp thôi việc; người lao động xem chế độ bảo hiểm thất nghiệp."
	default:
		return "số tiền trên là trợ cấp người sử dụng lao động trả cho thời gian chưa tham gia bảo hiểm thất nghiệp và chưa được chi trả, nếu đủ điều kiện được hưởng."
	}
}

// SeveranceFormulas maps each severance formula id to its pure
// implementation (variable names of formulas.yaml).
func SeveranceFormulas() map[string]func(map[string]float64) (map[string]float64, error) {
	months := func(in map[string]float64) ([]float64, error) {
		return need(in, "tong_thoi_gian_lam_viec_thang", "thoi_gian_tham_gia_bhtn_thang", "thoi_gian_da_chi_tra_thang")
	}
	return map[string]func(map[string]float64) (map[string]float64, error){
		FormulaAllowanceYears: func(in map[string]float64) (map[string]float64, error) {
			m, err := months(in)
			if err != nil {
				return nil, err
			}
			s, err := CalculateSeverance(SeveranceInput{Kind: AllowanceSeverance, TotalMonths: m[0], InsuredMonths: m[1], PaidMonths: m[2], AverageWage: 1, MonthsPerYear: 1})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"so_thang_tinh_tro_cap": s.Months, "so_nam_tinh_tro_cap": s.Years}, nil
		},
		FormulaSeverance: func(in map[string]float64) (map[string]float64, error) {
			m, err := months(in)
			if err != nil {
				return nil, err
			}
			v, err := need(in, "muc_huong_moi_nam", "tien_luong_binh_quan")
			if err != nil {
				return nil, err
			}
			s, err := CalculateSeverance(SeveranceInput{Kind: AllowanceSeverance, TotalMonths: m[0], InsuredMonths: m[1], PaidMonths: m[2], MonthsPerYear: v[0], AverageWage: v[1]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tro_cap_thoi_viec": s.Amount}, nil
		},
		FormulaJobLoss: func(in map[string]float64) (map[string]float64, error) {
			m, err := months(in)
			if err != nil {
				return nil, err
			}
			v, err := need(in, "muc_huong_moi_nam", "tien_luong_binh_quan", "so_thang_luong_toi_thieu")
			if err != nil {
				return nil, err
			}
			s, err := CalculateSeverance(SeveranceInput{Kind: AllowanceJobLoss, TotalMonths: m[0], InsuredMonths: m[1], PaidMonths: m[2], MonthsPerYear: v[0], AverageWage: v[1], MinimumMonths: &v[2]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tro_cap_mat_viec_lam": s.Amount}, nil
		},
	}
}
