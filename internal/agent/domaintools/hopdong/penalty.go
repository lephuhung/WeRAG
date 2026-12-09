package hopdong

import (
	"errors"
	"fmt"
	"strings"
)

// ToolContractPenalty is the agent tool that runs the penalty formulas.
const ToolContractPenalty = "calculate_contract_penalty"

// Penalty formula ids, as written in
// domain-packs/hop-dong-dan-su-thuong-mai/formulas.yaml.
const (
	FormulaPenaltyAgreed = "phat_vi_pham_thoa_thuan"
	FormulaPenaltyDaily  = "phat_vi_pham_theo_ngay"
	FormulaPenaltyCap    = "phat_vi_pham_theo_tran"
)

// PenaltyNotIncluded is what the calculation leaves out; it is part of
// every assumptions block. It states no rule of law: whether damages are
// owed on top of the penalty depends on the contract and the governing law.
const PenaltyNotIncluded = "Chỉ tính tiền phạt vi phạm; chưa tính bồi thường thiệt hại, lãi chậm trả hay chi phí khác. " +
	"Có được đòi đồng thời phạt vi phạm và bồi thường hay không tùy thỏa thuận trong hợp đồng và luật áp dụng (tra văn bản)."

// PenaltyInput are the figures of a penalty clause. The value of the
// breached part and the agreed rate come from the user and the contract;
// a statutory cap comes from the governing law found in the knowledge base.
// Whether a cap applies is always an explicit choice: Cap set, or
// NoCap true — never assumed.
type PenaltyInput struct {
	// Value is the value of the breached part of the obligation, in đồng
	// (gia_tri_vi_pham).
	Value float64
	// Rate is the agreed penalty rate in PERCENT (ty_le_phat): per breach,
	// or per day when Days is set.
	Rate float64
	// Days, when set, makes Rate a rate per day of breach
	// (so_ngay_vi_pham): the total rate is Rate × Days.
	Days *float64
	// Cap is the statutory cap on the total penalty rate in PERCENT
	// (muc_tran), looked up in the governing law.
	Cap *float64
	// CapBasis is the số hiệu (and article) the cap comes from
	// (can_cu_tran); required with Cap.
	CapBasis string
	// NoCap says, instead of Cap, that the governing law looked up sets no
	// cap on the penalty rate (khong_ap_dung_tran): an explicit choice,
	// never the default.
	NoCap bool
}

// Penalty is the result.
type Penalty struct {
	In          PenaltyInput
	TotalRate   float64 // Rate, or Rate × Days
	Agreed      float64 // tien_phat_thoa_thuan = Value × TotalRate ÷ 100
	HasCap      bool
	OverCap     bool    // TotalRate > Cap
	AtCap       float64 // tien_phat_theo_tran = Value × Cap ÷ 100
	Applicable  float64 // tien_phat_ap_dung: Agreed, or AtCap when over the cap
	Assumptions []string
}

// CalculatePenalty computes the penalty of a clause and, given a cap,
// whether the agreed rate exceeds it.
func CalculatePenalty(in PenaltyInput) (*Penalty, error) {
	if err := checkAmount("Giá trị phần nghĩa vụ bị vi phạm", in.Value); err != nil {
		return nil, err
	}
	if err := checkPercent("Tỷ lệ phạt", in.Rate); err != nil {
		return nil, err
	}
	total := in.Rate
	if in.Days != nil {
		if err := checkDays("Số ngày vi phạm", *in.Days); err != nil {
			return nil, err
		}
		total = in.Rate * *in.Days
	}
	switch {
	case in.Cap != nil && in.NoCap:
		return nil, errors.New("Chỉ dùng một trong hai: mức trần (muc_tran) hoặc khong_ap_dung_tran = true")
	case in.Cap == nil && !in.NoCap:
		return nil, errors.New("Cần xác định trần mức phạt: nhập muc_tran (tỷ lệ % trần tra trong luật áp dụng) kèm can_cu_tran, " +
			"hoặc đặt khong_ap_dung_tran = true khi luật áp dụng đã tra không giới hạn mức phạt")
	}
	if in.Cap != nil {
		if err := checkPercent("Mức trần phạt vi phạm", *in.Cap); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.CapBasis) == "" {
			return nil, errors.New("Có muc_tran thì cần can_cu_tran: số hiệu văn bản và điều quy định mức trần, đã tra trong lượt này")
		}
	}
	out := &Penalty{In: in, TotalRate: total, Agreed: in.Value * total / 100}
	out.Applicable = out.Agreed
	if in.Cap != nil {
		out.HasCap = true
		out.AtCap = in.Value * *in.Cap / 100
		out.OverCap = total > *in.Cap
		if out.OverCap {
			out.Applicable = out.AtCap
		}
	}
	out.Assumptions = penaltyAssumptions(out)
	return out, nil
}

func penaltyAssumptions(p *Penalty) []string {
	in := p.In
	a := []string{
		"Giá trị phần nghĩa vụ bị vi phạm " + FormatVND(in.Value) + " là số người hỏi cung cấp, chưa được kiểm tra; " +
			"phạt tính trên giá trị phần nghĩa vụ bị vi phạm, không phải trên tổng giá trị hợp đồng, trừ khi đó chính là phần bị vi phạm.",
		"Tỷ lệ phạt " + FormatPercent(in.Rate) + " là tỷ lệ các bên thỏa thuận trong hợp đồng (người hỏi cung cấp).",
	}
	if in.Days != nil {
		a = append(a, fmt.Sprintf("Tỷ lệ phạt tính theo ngày: %s × %.0f ngày vi phạm = %s; số ngày do người hỏi cung cấp.",
			FormatPercent(in.Rate), *in.Days, FormatPercent(p.TotalRate)))
	}
	switch {
	case p.HasCap:
		a = append(a, "Mức trần "+FormatPercent(*in.Cap)+" theo "+strings.TrimSpace(in.CapBasis)+
			" là tham số tra trong văn bản; chỉ đúng khi hợp đồng thuộc phạm vi của văn bản đó (ví dụ quan hệ thương mại) và văn bản còn hiệu lực ở thời điểm giao kết.")
	case in.NoCap:
		a = append(a, "Không áp dụng trần mức phạt: người gọi công cụ đã xác nhận luật áp dụng cho hợp đồng này không giới hạn mức phạt; "+
			"nếu hợp đồng thuộc luật chuyên ngành hoặc luật thương mại có trần thì kết quả này không dùng được.")
	}
	a = append(a,
		"Trường hợp nhiều vi phạm trong cùng hợp đồng: cách cộng các khoản phạt và trần áp dụng cho tổng mức phạt tra theo văn bản; công cụ chỉ tính tỷ lệ đã nhập.",
		PenaltyNotIncluded,
	)
	return a
}

// Render is the report the model reads and the answer block.
func (p *Penalty) Render() string {
	in := p.In
	var b strings.Builder
	b.WriteString("Phạt vi phạm hợp đồng\n")
	row := func(k, v string) { fmt.Fprintf(&b, "- %s: %s\n", k, v) }
	row("Giá trị phần nghĩa vụ bị vi phạm", FormatVND(in.Value))
	if in.Days != nil {
		row("Tỷ lệ phạt mỗi ngày", FormatPercent(in.Rate))
		row("Số ngày vi phạm", fmt.Sprintf("%.0f", *in.Days))
	}
	row("Tỷ lệ phạt thỏa thuận (tổng)", FormatPercent(p.TotalRate))
	row("Tiền phạt theo thỏa thuận", FormatVND(p.Agreed))
	if p.HasCap {
		row("Mức trần theo "+strings.TrimSpace(in.CapBasis), FormatPercent(*in.Cap))
		row("Tiền phạt ở mức trần", FormatVND(p.AtCap))
	} else {
		row("Mức trần", "không áp dụng (đã xác nhận khi gọi công cụ)")
	}
	row("Tiền phạt tối đa có thể yêu cầu", FormatVND(p.Applicable))
	fmt.Fprintf(&b, "\nĐọc kết quả: %s\n", p.Reading())
	b.WriteString("\nGiả định:\n")
	for _, a := range p.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}

// Reading states the outcome in words.
func (p *Penalty) Reading() string {
	switch {
	case p.OverCap:
		return fmt.Sprintf("tỷ lệ phạt thỏa thuận %s VƯỢT mức trần %s → phần vượt trần không được áp dụng; tiền phạt tối đa có thể yêu cầu là %s (thay vì %s).",
			FormatPercent(p.TotalRate), FormatPercent(*p.In.Cap), FormatVND(p.AtCap), FormatVND(p.Agreed))
	case p.HasCap:
		return fmt.Sprintf("tỷ lệ phạt thỏa thuận %s không vượt mức trần %s → tiền phạt theo thỏa thuận %s.",
			FormatPercent(p.TotalRate), FormatPercent(*p.In.Cap), FormatVND(p.Agreed))
	default:
		return fmt.Sprintf("không áp dụng trần → tiền phạt theo thỏa thuận %s.", FormatVND(p.Agreed))
	}
}

// PenaltyFormulas maps each penalty formula id of the pack to its pure
// implementation (variable names of formulas.yaml).
func PenaltyFormulas() map[string]func(map[string]float64) (map[string]float64, error) {
	return map[string]func(map[string]float64) (map[string]float64, error){
		FormulaPenaltyAgreed: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "gia_tri_vi_pham", "ty_le_phat")
			if err != nil {
				return nil, err
			}
			p, err := CalculatePenalty(PenaltyInput{Value: v[0], Rate: v[1], NoCap: true})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_phat_thoa_thuan": p.Agreed}, nil
		},
		FormulaPenaltyDaily: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "gia_tri_vi_pham", "ty_le_phat", "so_ngay_vi_pham")
			if err != nil {
				return nil, err
			}
			p, err := CalculatePenalty(PenaltyInput{Value: v[0], Rate: v[1], Days: &v[2], NoCap: true})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"ty_le_phat_tong": p.TotalRate, "tien_phat_thoa_thuan": p.Agreed}, nil
		},
		FormulaPenaltyCap: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "gia_tri_vi_pham", "ty_le_phat", "muc_tran")
			if err != nil {
				return nil, err
			}
			p, err := CalculatePenalty(PenaltyInput{Value: v[0], Rate: v[1], Cap: &v[2], CapBasis: "formulas.yaml"})
			if err != nil {
				return nil, err
			}
			over := 0.0
			if p.OverCap {
				over = 1
			}
			return map[string]float64{"tien_phat_thoa_thuan": p.Agreed, "tien_phat_theo_tran": p.AtCap,
				"tien_phat_ap_dung": p.Applicable, "vuot_tran": over}, nil
		},
	}
}
