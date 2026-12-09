package hopdong

import (
	"errors"
	"fmt"
	"strings"
)

// ToolLatePaymentInterest is the agent tool that runs the interest formulas.
const ToolLatePaymentInterest = "calculate_late_payment_interest"

// Interest formula ids, as written in formulas.yaml.
const (
	FormulaLateInterest      = "lai_cham_tra"
	FormulaLateInterestLimit = "lai_cham_tra_gioi_han"
)

// InterestNotIncluded is what the calculation leaves out; it is part of
// every assumptions block.
const InterestNotIncluded = "Lãi đơn trên số tiền chậm trả, không tính lãi trên lãi (lãi nhập gốc); chưa tính phạt vi phạm, bồi thường thiệt hại hay lãi của các kỳ khác. " +
	"Lãi suất áp dụng khi các bên không thỏa thuận, và việc tính lãi trên nợ lãi, tra theo văn bản (không do công cụ quyết định)."

// allowedDayBases are the day-count conventions accepted: the contract (or
// the user) chooses one; Nghị quyết 01/2019/NQ-HĐTP writes the time as
// "thời gian chậm trả" and fixes no convention, so none is assumed.
var allowedDayBases = map[float64]bool{360: true, 365: true, 366: true}

// InterestInput are the figures of a late payment. Amount, days and the
// agreed rate come from the user and the contract; the day-count basis is
// asked, not assumed; the interest-rate limit comes from the law found in
// the knowledge base.
type InterestInput struct {
	// Amount is the sum paid late, in đồng (so_tien_cham_tra).
	Amount float64
	// Rate is the annual interest rate in PERCENT a year (lai_suat_nam).
	Rate float64
	// Days is the number of days late (so_ngay_cham_tra).
	Days float64
	// DayBasis is the number of days in the year the annual rate is spread
	// over (so_ngay_co_so_nam): 360, 365 or 366.
	DayBasis float64
	// Limit is the interest-rate limit in PERCENT a year
	// (lai_suat_gioi_han), looked up in the law; optional.
	Limit *float64
	// LimitBasis is the số hiệu (and article) of the limit
	// (can_cu_gioi_han); required with Limit.
	LimitBasis string
}

// Interest is the result.
type Interest struct {
	In          InterestInput
	Interest    float64 // tien_lai = Amount × Rate ÷ 100 × Days ÷ DayBasis
	HasLimit    bool
	OverLimit   bool    // Rate > Limit
	AtLimit     float64 // tien_lai_theo_gioi_han
	Excess      float64 // phan_vuot = Interest − AtLimit when over, else 0
	Applicable  float64 // Interest, or AtLimit when over the limit
	Assumptions []string
}

// CalculateLateInterest computes simple interest on a late payment and,
// given a limit, the part of it above the limit.
func CalculateLateInterest(in InterestInput) (*Interest, error) {
	if err := checkAmount("Số tiền chậm trả", in.Amount); err != nil {
		return nil, err
	}
	if !finite(in.Rate) || in.Rate <= 0 || in.Rate >= 100 {
		return nil, errors.New("Lãi suất ghi theo PHẦN TRĂM MỖI NĂM, lớn hơn 0 và nhỏ hơn 100 (ví dụ 10 cho 10%/năm)")
	}
	if in.Rate < 0.1 {
		// 0.05 is a daily or monthly rate typed for an annual one
		return nil, fmt.Errorf("Lãi suất năm %v%% quá nhỏ: nếu hợp đồng ghi lãi suất theo ngày hoặc theo tháng, quy đổi ra lãi suất NĂM theo cách hợp đồng quy định rồi gọi lại", in.Rate)
	}
	if err := checkDays("Số ngày chậm trả", in.Days); err != nil {
		return nil, err
	}
	if !allowedDayBases[in.DayBasis] {
		return nil, errors.New("Số ngày cơ sở của năm (so_ngay_co_so_nam) phải là 360, 365 hoặc 366, theo thỏa thuận trong hợp đồng; không có thì hỏi người dùng")
	}
	if in.Limit != nil {
		if l := *in.Limit; !finite(l) || l <= 0 || l >= 100 {
			return nil, errors.New("Lãi suất giới hạn ghi theo PHẦN TRĂM MỖI NĂM, lớn hơn 0 và nhỏ hơn 100")
		}
		if strings.TrimSpace(in.LimitBasis) == "" {
			return nil, errors.New("Có lai_suat_gioi_han thì cần can_cu_gioi_han: số hiệu văn bản và điều quy định lãi suất giới hạn, đã tra trong lượt này")
		}
	}
	out := &Interest{In: in, Interest: in.Amount * in.Rate / 100 * in.Days / in.DayBasis}
	out.Applicable = out.Interest
	if in.Limit != nil {
		out.HasLimit = true
		out.AtLimit = in.Amount * *in.Limit / 100 * in.Days / in.DayBasis
		out.OverLimit = in.Rate > *in.Limit
		if out.OverLimit {
			out.Excess = out.Interest - out.AtLimit
			out.Applicable = out.AtLimit
		}
	}
	out.Assumptions = interestAssumptions(out)
	return out, nil
}

func interestAssumptions(c *Interest) []string {
	in := c.In
	a := []string{
		fmt.Sprintf("Số tiền chậm trả %s và %.0f ngày chậm trả là số người hỏi cung cấp, chưa được kiểm tra; "+
			"thời điểm bắt đầu và kết thúc tính chậm trả theo hợp đồng và văn bản áp dụng.", FormatVND(in.Amount), in.Days),
		"Lãi suất " + FormatPercent(in.Rate) + "/năm là lãi suất người hỏi cung cấp (thỏa thuận trong hợp đồng hoặc mức tra được trong văn bản).",
		fmt.Sprintf("Năm tính lãi %.0f ngày theo thỏa thuận hoặc lựa chọn của người hỏi; văn bản hướng dẫn không ấn định số ngày cơ sở, đổi số ngày cơ sở thì tiền lãi đổi theo.", in.DayBasis),
	}
	if c.HasLimit {
		a = append(a, "Lãi suất giới hạn "+FormatPercent(*in.Limit)+"/năm theo "+strings.TrimSpace(in.LimitBasis)+
			" là tham số tra trong văn bản; chỉ đúng khi hợp đồng thuộc phạm vi áp dụng của giới hạn đó (luật khác có thể quy định khác) tại thời điểm giao kết.")
	}
	a = append(a, InterestNotIncluded)
	return a
}

// Render is the report the model reads and the answer block.
func (c *Interest) Render() string {
	in := c.In
	var b strings.Builder
	b.WriteString("Lãi chậm trả\n")
	row := func(k, v string) { fmt.Fprintf(&b, "- %s: %s\n", k, v) }
	row("Số tiền chậm trả", FormatVND(in.Amount))
	row("Lãi suất", FormatPercent(in.Rate)+"/năm")
	row("Số ngày chậm trả", fmt.Sprintf("%.0f", in.Days))
	row("Số ngày cơ sở của năm", fmt.Sprintf("%.0f", in.DayBasis))
	row("Tiền lãi theo lãi suất trên", FormatVND(c.Interest))
	if c.HasLimit {
		row("Lãi suất giới hạn theo "+strings.TrimSpace(in.LimitBasis), FormatPercent(*in.Limit)+"/năm")
		row("Tiền lãi ở mức lãi suất giới hạn", FormatVND(c.AtLimit))
		if c.OverLimit {
			row("Phần tiền lãi vượt giới hạn", FormatVND(c.Excess))
		}
		row("Tiền lãi tối đa có thể yêu cầu", FormatVND(c.Applicable))
	}
	fmt.Fprintf(&b, "\nĐọc kết quả: %s\n", c.Reading())
	b.WriteString("\nGiả định:\n")
	for _, a := range c.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}

// Reading states the outcome in words.
func (c *Interest) Reading() string {
	switch {
	case c.OverLimit:
		return fmt.Sprintf("lãi suất %s/năm VƯỢT lãi suất giới hạn %s/năm → phần vượt (%s) không có hiệu lực theo giới hạn đã nhập; tiền lãi tối đa có thể yêu cầu là %s.",
			FormatPercent(c.In.Rate), FormatPercent(*c.In.Limit), FormatVND(c.Excess), FormatVND(c.AtLimit))
	case c.HasLimit:
		return fmt.Sprintf("lãi suất %s/năm không vượt lãi suất giới hạn %s/năm → tiền lãi chậm trả %s.",
			FormatPercent(c.In.Rate), FormatPercent(*c.In.Limit), FormatVND(c.Interest))
	default:
		return fmt.Sprintf("tiền lãi chậm trả %s (chưa so với lãi suất giới hạn).", FormatVND(c.Interest))
	}
}

// InterestFormulas maps each interest formula id of the pack to its pure
// implementation (variable names of formulas.yaml).
func InterestFormulas() map[string]func(map[string]float64) (map[string]float64, error) {
	base := func(in map[string]float64) (InterestInput, error) {
		v, err := need(in, "so_tien_cham_tra", "lai_suat_nam", "so_ngay_cham_tra", "so_ngay_co_so_nam")
		if err != nil {
			return InterestInput{}, err
		}
		return InterestInput{Amount: v[0], Rate: v[1], Days: v[2], DayBasis: v[3]}, nil
	}
	return map[string]func(map[string]float64) (map[string]float64, error){
		FormulaLateInterest: func(in map[string]float64) (map[string]float64, error) {
			i, err := base(in)
			if err != nil {
				return nil, err
			}
			c, err := CalculateLateInterest(i)
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_lai": c.Interest}, nil
		},
		FormulaLateInterestLimit: func(in map[string]float64) (map[string]float64, error) {
			i, err := base(in)
			if err != nil {
				return nil, err
			}
			v, err := need(in, "lai_suat_gioi_han")
			if err != nil {
				return nil, err
			}
			i.Limit, i.LimitBasis = &v[0], "formulas.yaml"
			c, err := CalculateLateInterest(i)
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_lai": c.Interest, "tien_lai_theo_gioi_han": c.AtLimit,
				"phan_vuot": c.Excess, "tien_lai_ap_dung": c.Applicable}, nil
		},
	}
}
