package laodong

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// ToolSocialInsurance is the agent tool that runs the contribution formulas.
const ToolSocialInsurance = "calculate_social_insurance_contribution"

// Contribution formula ids, as written in formulas.yaml.
const (
	FormulaSocialInsurance       = "dong_bhxh_bat_buoc"
	FormulaOccupationalInsurance = "dong_bh_tai_nan_lao_dong"
	FormulaHealthInsurance       = "dong_bhyt"
	FormulaUnemployment          = "dong_bhtn"
)

// InsuranceInput are the figures of one employee's monthly contributions.
// The wage comes from the user; every rate and cap comes from the
// documents found in the knowledge base. The optional insurances are left
// out when their rates are not given — never filled in.
type InsuranceInput struct {
	// Wage is the monthly wage the contributions are based on, before the
	// cap, đồng (tien_luong_dong).
	Wage float64
	// SocialCap is the highest wage social and health insurance are based
	// on, đồng (muc_tran_bhxh).
	SocialCap float64
	// Social insurance rates in PERCENT (ty_le_bhxh_nld, ty_le_bhxh_nsdld).
	SocialEmployee, SocialEmployer float64
	// OccupationalRate is the employer's occupational accident and disease
	// fund rate in PERCENT (ty_le_tai_nan_lao_dong); optional.
	OccupationalRate *float64
	// Health insurance rates in PERCENT (ty_le_bhyt_nld, ty_le_bhyt_nsdld);
	// optional, both or neither.
	HealthEmployee, HealthEmployer *float64
	// Unemployment insurance rates in PERCENT (ty_le_bhtn_nld,
	// ty_le_bhtn_nsdld) and their own cap (muc_tran_bhtn); optional, all
	// three or none.
	UnemploymentEmployee, UnemploymentEmployer, UnemploymentCap *float64
}

// Insurance is the result.
type Insurance struct {
	In                                            InsuranceInput
	SocialBase, UnemploymentBase                  float64
	SocialEmployee, SocialEmployer                float64
	Occupational                                  float64
	HealthEmployee, HealthEmployer                float64
	UnemploymentEmployee, UnemploymentEmployerPay float64
	TotalEmployee, TotalEmployer                  float64
	Assumptions                                   []string
}

// maxContributionRate bounds one contribution rate (percent).
const maxContributionRate = 50

// CalculateInsurance computes the monthly contributions of the employee and
// the employer: each base is the wage capped by its cap, each amount the
// base × its rate.
func CalculateInsurance(in InsuranceInput) (*Insurance, error) {
	if err := checkAmount("Tiền lương làm căn cứ đóng", in.Wage, true); err != nil {
		return nil, err
	}
	if err := checkAmount("Mức trần tiền lương đóng BHXH", in.SocialCap, true); err != nil {
		return nil, err
	}
	rate := func(label string, v float64) error {
		// a fraction typed for a percent (0.08 for 8 %) is under 0.1; the
		// smallest legal rate is above that
		if !finite(v) || v < 0 || v > maxContributionRate || (v > 0 && v < 0.1) {
			return fmt.Errorf("%s ghi theo PHẦN TRĂM, từ 0,1 đến %d (ví dụ 8 cho 8%%, 0.5 cho 0,5%%); %v không hợp lệ", label, maxContributionRate, v)
		}
		return nil
	}
	if err := rate("Tỷ lệ đóng BHXH của người lao động", in.SocialEmployee); err != nil {
		return nil, err
	}
	if err := rate("Tỷ lệ đóng BHXH của người sử dụng lao động", in.SocialEmployer); err != nil {
		return nil, err
	}
	if in.OccupationalRate != nil {
		if err := rate("Tỷ lệ đóng quỹ bảo hiểm tai nạn lao động, bệnh nghề nghiệp", *in.OccupationalRate); err != nil {
			return nil, err
		}
	}
	if (in.HealthEmployee == nil) != (in.HealthEmployer == nil) {
		return nil, errors.New("BHYT cần cả hai tỷ lệ: ty_le_bhyt_nld và ty_le_bhyt_nsdld")
	}
	if in.HealthEmployee != nil {
		if err := rate("Tỷ lệ đóng BHYT của người lao động", *in.HealthEmployee); err != nil {
			return nil, err
		}
		if err := rate("Tỷ lệ đóng BHYT của người sử dụng lao động", *in.HealthEmployer); err != nil {
			return nil, err
		}
	}
	n := 0
	for _, p := range []*float64{in.UnemploymentEmployee, in.UnemploymentEmployer, in.UnemploymentCap} {
		if p != nil {
			n++
		}
	}
	if n != 0 && n != 3 {
		return nil, errors.New("BHTN cần đủ ba tham số: ty_le_bhtn_nld, ty_le_bhtn_nsdld và muc_tran_bhtn (mức trần riêng của BHTN)")
	}
	if n == 3 {
		if err := rate("Tỷ lệ đóng BHTN của người lao động", *in.UnemploymentEmployee); err != nil {
			return nil, err
		}
		if err := rate("Tỷ lệ đóng BHTN của người sử dụng lao động", *in.UnemploymentEmployer); err != nil {
			return nil, err
		}
		if err := checkAmount("Mức trần tiền lương đóng BHTN", *in.UnemploymentCap, true); err != nil {
			return nil, err
		}
	}

	out := &Insurance{In: in, SocialBase: math.Min(in.Wage, in.SocialCap)}
	out.SocialEmployee = out.SocialBase * in.SocialEmployee / 100
	out.SocialEmployer = out.SocialBase * in.SocialEmployer / 100
	if in.OccupationalRate != nil {
		out.Occupational = out.SocialBase * *in.OccupationalRate / 100
	}
	if in.HealthEmployee != nil {
		out.HealthEmployee = out.SocialBase * *in.HealthEmployee / 100
		out.HealthEmployer = out.SocialBase * *in.HealthEmployer / 100
	}
	if n == 3 {
		out.UnemploymentBase = math.Min(in.Wage, *in.UnemploymentCap)
		out.UnemploymentEmployee = out.UnemploymentBase * *in.UnemploymentEmployee / 100
		out.UnemploymentEmployerPay = out.UnemploymentBase * *in.UnemploymentEmployer / 100
	}
	out.TotalEmployee = out.SocialEmployee + out.HealthEmployee + out.UnemploymentEmployee
	out.TotalEmployer = out.SocialEmployer + out.Occupational + out.HealthEmployer + out.UnemploymentEmployerPay

	a := []string{
		"Tiền lương làm căn cứ đóng " + FormatVND(in.Wage) + " là số người hỏi cung cấp: tiền lương tháng gồm mức lương, phụ cấp lương và các khoản bổ sung trả thường xuyên, ổn định theo hợp đồng (không gồm khoản biến động theo năng suất, phúc lợi).",
		"Mức trần " + FormatVND(in.SocialCap) + " áp dụng cho BHXH" + map[bool]string{true: ", BHYT", false: ""}[in.HealthEmployee != nil] + " là mức tra trong văn bản tại tháng đóng; các tỷ lệ là mức tra trong văn bản cho đúng đối tượng.",
	}
	if n == 3 {
		a = append(a, "BHTN tính trên tiền lương tối đa bằng mức trần riêng "+FormatVND(*in.UnemploymentCap)+" (mức tra trong văn bản tại tháng đóng).")
	}
	var missing []string
	if in.OccupationalRate == nil {
		missing = append(missing, "quỹ bảo hiểm tai nạn lao động, bệnh nghề nghiệp")
	}
	if in.HealthEmployee == nil {
		missing = append(missing, "BHYT")
	}
	if n == 0 {
		missing = append(missing, "BHTN")
	}
	if len(missing) > 0 {
		a = append(a, "Chưa tính "+strings.Join(missing, ", ")+" (không có tỷ lệ khi gọi công cụ).")
	}
	a = append(a,
		"Không kiểm tra người lao động có thuộc diện đóng từng loại bảo hiểm hay không, mức tiền lương thấp nhất được dùng làm căn cứ đóng, tháng không đóng do nghỉ không lương; chưa tính kinh phí công đoàn.",
	)
	out.Assumptions = a
	return out, nil
}

// Render is the report the model reads and the answer block.
func (s *Insurance) Render() string {
	in := s.In
	var b strings.Builder
	b.WriteString("Số tiền đóng bảo hiểm bắt buộc hằng tháng\n")
	row := func(k, v string) { fmt.Fprintf(&b, "- %s: %s\n", k, v) }
	row("Tiền lương làm căn cứ đóng", FormatVND(in.Wage))
	capped := ""
	if in.Wage > in.SocialCap {
		capped = " (bằng mức trần)"
	}
	row("Tiền lương tính đóng BHXH"+map[bool]string{true: ", BHYT", false: ""}[in.HealthEmployee != nil]+capped, FormatVND(s.SocialBase))
	b.WriteString("\nNgười lao động đóng:\n")
	row("BHXH ("+FormatPercent(in.SocialEmployee)+")", FormatVND(s.SocialEmployee))
	if in.HealthEmployee != nil {
		row("BHYT ("+FormatPercent(*in.HealthEmployee)+")", FormatVND(s.HealthEmployee))
	}
	if in.UnemploymentEmployee != nil {
		row("BHTN ("+FormatPercent(*in.UnemploymentEmployee)+" × "+FormatVND(s.UnemploymentBase)+")", FormatVND(s.UnemploymentEmployee))
	}
	row("Cộng người lao động", FormatVND(s.TotalEmployee))
	b.WriteString("\nNgười sử dụng lao động đóng:\n")
	row("BHXH ("+FormatPercent(in.SocialEmployer)+")", FormatVND(s.SocialEmployer))
	if in.OccupationalRate != nil {
		row("Quỹ bảo hiểm tai nạn lao động, bệnh nghề nghiệp ("+FormatPercent(*in.OccupationalRate)+")", FormatVND(s.Occupational))
	}
	if in.HealthEmployer != nil {
		row("BHYT ("+FormatPercent(*in.HealthEmployer)+")", FormatVND(s.HealthEmployer))
	}
	if in.UnemploymentEmployer != nil {
		row("BHTN ("+FormatPercent(*in.UnemploymentEmployer)+" × "+FormatVND(s.UnemploymentBase)+")", FormatVND(s.UnemploymentEmployerPay))
	}
	row("Cộng người sử dụng lao động", FormatVND(s.TotalEmployer))
	row("Tổng cả hai bên", FormatVND(s.TotalEmployee+s.TotalEmployer))
	b.WriteString("\nĐọc kết quả: người sử dụng lao động trích phần của người lao động từ lương và nộp cùng phần của mình cho cơ quan bảo hiểm xã hội theo kỳ đóng.\n")
	b.WriteString("\nGiả định:\n")
	for _, a := range s.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}

// InsuranceFormulas maps each contribution formula id to its pure
// implementation (variable names of formulas.yaml).
func InsuranceFormulas() map[string]func(map[string]float64) (map[string]float64, error) {
	return map[string]func(map[string]float64) (map[string]float64, error){
		FormulaSocialInsurance: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "tien_luong_dong", "muc_tran_bhxh", "ty_le_bhxh_nld", "ty_le_bhxh_nsdld")
			if err != nil {
				return nil, err
			}
			s, err := CalculateInsurance(InsuranceInput{Wage: v[0], SocialCap: v[1], SocialEmployee: v[2], SocialEmployer: v[3]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_luong_tinh_dong": s.SocialBase, "bhxh_nld": s.SocialEmployee, "bhxh_nsdld": s.SocialEmployer}, nil
		},
		FormulaOccupationalInsurance: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "tien_luong_dong", "muc_tran_bhxh", "ty_le_tai_nan_lao_dong")
			if err != nil {
				return nil, err
			}
			s, err := CalculateInsurance(InsuranceInput{Wage: v[0], SocialCap: v[1], SocialEmployee: 0, SocialEmployer: 0, OccupationalRate: &v[2]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tai_nan_lao_dong_nsdld": s.Occupational}, nil
		},
		FormulaHealthInsurance: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "tien_luong_dong", "muc_tran_bhxh", "ty_le_bhyt_nld", "ty_le_bhyt_nsdld")
			if err != nil {
				return nil, err
			}
			s, err := CalculateInsurance(InsuranceInput{Wage: v[0], SocialCap: v[1], HealthEmployee: &v[2], HealthEmployer: &v[3]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"bhyt_nld": s.HealthEmployee, "bhyt_nsdld": s.HealthEmployer}, nil
		},
		FormulaUnemployment: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "tien_luong_dong", "muc_tran_bhtn", "ty_le_bhtn_nld", "ty_le_bhtn_nsdld")
			if err != nil {
				return nil, err
			}
			// the social cap is not read by this formula; the wage stands in
			s, err := CalculateInsurance(InsuranceInput{Wage: v[0], SocialCap: v[0], UnemploymentCap: &v[1], UnemploymentEmployee: &v[2], UnemploymentEmployer: &v[3]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"bhtn_nld": s.UnemploymentEmployee, "bhtn_nsdld": s.UnemploymentEmployerPay}, nil
		},
	}
}
