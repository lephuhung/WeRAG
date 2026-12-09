// Package datdai holds the fixed-formula calculations of the dat-dai-nha-o
// domain pack (docs/domain-pack-standard.md §4.1): the costs of transferring
// a house or land (lệ phí trước bạ, thuế TNCN) and the land use fee
// (tiền sử dụng đất) when a household converts land to residential land.
//
// Everything here is a pure function: no I/O, no network, no database, no
// files, and no default for any legal parameter (rate, land price, quota).
// The caller — the agent tools in internal/agent/tools — only parses the
// model's arguments and renders the result. The legal wording of each
// formula and its basis live in domain-packs/dat-dai-nha-o/formulas.yaml.
package datdai

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ToolTransferCosts is the agent tool that runs the transfer formulas.
const ToolTransferCosts = "calculate_property_transfer_costs"

// Formula ids of the transfer tool, as written in formulas.yaml.
const (
	FormulaTransferBase  = "gia_tinh_nghia_vu_nha_dat"
	FormulaRegistration  = "le_phi_truoc_ba_nha_dat"
	FormulaTransferPIT   = "thue_tncn_chuyen_nhuong_nha_dat"
	FormulaTransferTotal = "tong_chi_phi_sang_ten_nha_dat"
)

// maxAmount bounds every amount in đồng: far above any household deal, low
// enough that a misplaced exponent is refused instead of printed.
const maxAmount = 1e15

// maxArea bounds an area in m² (100 km²).
const maxArea = 1e8

// TransferNotIncluded is what the transfer calculation leaves out; it is
// part of every assumptions block.
const TransferNotIncluded = "Chưa tính phí công chứng, phí thẩm định hồ sơ, phí đo đạc, lệ phí cấp giấy chứng nhận, các khoản giảm tạm thời và tiền sử dụng đất còn nợ (nếu có)."

// TransferInput are the figures of a transfer. The contract price, the land
// area and the house value come from the user or the papers; the land unit
// price, the fee ratio and the tax rate come from the documents found in
// the knowledge base. No legal parameter has a default.
type TransferInput struct {
	// ContractPrice is the total price written in the contract, đồng
	// (gia_hop_dong).
	ContractPrice float64
	// LandArea is the land area, m² (dien_tich_dat).
	LandArea float64
	// LandUnitPrice is the land price per m² of the provincial bảng giá đất
	// (× hệ số điều chỉnh giá đất if any), đồng/m² (don_gia_dat_bang_gia).
	LandUnitPrice float64
	// HouseValue is the value of the house by the provincial price for
	// lệ phí trước bạ (floor area × price per m² × remaining quality), đồng;
	// 0 for land only (gia_tri_nha_theo_ubnd).
	HouseValue float64
	// ContractLand and ContractHouse are the land and house prices when the
	// contract writes them separately (gia_dat_hop_dong, gia_nha_hop_dong);
	// both or neither, and they add up to ContractPrice.
	ContractLand, ContractHouse *float64
	// FeeRatio is the lệ phí trước bạ ratio for houses and land, in PERCENT
	// (ty_le_le_phi_truoc_ba).
	FeeRatio float64
	// PITRate is the personal income tax rate on the transfer price, in
	// PERCENT (thue_suat_tncn).
	PITRate float64
}

// TransferCosts is the result.
type TransferCosts struct {
	In          TransferInput
	LandState   float64 // dien_tich_dat × don_gia_dat_bang_gia
	StateValue  float64 // LandState + HouseValue
	Base        float64 // giá tính lệ phí trước bạ = giá tính thuế TNCN
	ContractUse bool    // the contract price (or every split part) was used
	Split       bool
	Fee         float64 // le_phi_truoc_ba
	PIT         float64 // thue_tncn
	Total       float64
	Assumptions []string
}

// CalculateTransferCosts computes the base, lệ phí trước bạ and thuế TNCN
// of a transfer of a house or land.
func CalculateTransferCosts(in TransferInput) (*TransferCosts, error) {
	switch {
	case !finite(in.ContractPrice) || in.ContractPrice <= 0 || in.ContractPrice > maxAmount:
		return nil, fmt.Errorf("Giá trên hợp đồng phải là số đồng lớn hơn 0, không quá %s", FormatVND(maxAmount))
	case !finite(in.LandArea) || in.LandArea <= 0 || in.LandArea > maxArea:
		return nil, errors.New("Diện tích đất phải là số m² lớn hơn 0")
	case !finite(in.LandUnitPrice) || in.LandUnitPrice <= 0 || in.LandUnitPrice > maxAmount:
		return nil, errors.New("Đơn giá đất theo bảng giá đất phải là số đồng/m² lớn hơn 0 (ví dụ 12 triệu = 12000000)")
	case !finite(in.HouseValue) || in.HouseValue < 0 || in.HouseValue > maxAmount:
		return nil, errors.New("Giá trị nhà theo giá Ủy ban nhân dân cấp tỉnh phải là số đồng không âm (0 nếu chỉ có đất)")
	case (in.ContractLand == nil) != (in.ContractHouse == nil):
		return nil, errors.New("Giá đất và giá nhà trên hợp đồng phải có cả hai (khi hợp đồng ghi riêng) hoặc bỏ cả hai")
	}
	fee, err := percentRate("Tỷ lệ lệ phí trước bạ", in.FeeRatio)
	if err != nil {
		return nil, err
	}
	pit, err := percentRate("Thuế suất thuế TNCN", in.PITRate)
	if err != nil {
		return nil, err
	}
	out := &TransferCosts{In: in, LandState: in.LandArea * in.LandUnitPrice}
	if out.LandState > maxAmount {
		return nil, errors.New("Diện tích × đơn giá đất vượt giới hạn; kiểm tra lại đơn vị (m², đồng/m²)")
	}
	out.StateValue = out.LandState + in.HouseValue
	if in.ContractLand != nil {
		land, house := *in.ContractLand, *in.ContractHouse
		if !finite(land) || !finite(house) || land < 0 || house < 0 {
			return nil, errors.New("Giá đất và giá nhà trên hợp đồng phải là số đồng không âm")
		}
		if math.Abs(land+house-in.ContractPrice) > 1 {
			return nil, fmt.Errorf("Giá đất (%s) + giá nhà (%s) trên hợp đồng phải bằng giá hợp đồng %s",
				FormatVND(land), FormatVND(house), FormatVND(in.ContractPrice))
		}
		out.Split = true
		out.Base = math.Max(land, out.LandState) + math.Max(house, in.HouseValue)
		out.ContractUse = land >= out.LandState && house >= in.HouseValue
	} else {
		out.ContractUse = in.ContractPrice >= out.StateValue
		out.Base = math.Max(in.ContractPrice, out.StateValue)
	}
	out.Fee = out.Base * fee
	out.PIT = out.Base * pit
	out.Total = out.Fee + out.PIT
	out.Assumptions = transferAssumptions(out, fee, pit)
	return out, nil
}

func transferAssumptions(c *TransferCosts, fee, pit float64) []string {
	in := c.In
	a := []string{
		"Giá hợp đồng " + FormatVND(in.ContractPrice) + ", diện tích đất " + FormatNumber(in.LandArea) +
			" m² và giá trị nhà theo giá Ủy ban nhân dân cấp tỉnh " + FormatVND(in.HouseValue) + " là số người hỏi cung cấp, chưa được kiểm tra.",
		"Đơn giá đất " + FormatVND(in.LandUnitPrice) + "/m², tỷ lệ lệ phí trước bạ " + FormatPercent(fee) + " và thuế suất thuế TNCN " +
			FormatPercent(pit) + " là tham số tra trong văn bản hiện hành (bảng giá đất của tỉnh tại thời điểm kê khai); phải đối chiếu lại khi nộp hồ sơ.",
	}
	if c.Split {
		a = append(a, "Hợp đồng ghi riêng giá đất và giá nhà: mỗi phần thấp hơn giá nhà nước thì lấy giá nhà nước cho phần đó.")
	} else {
		a = append(a, "Hợp đồng không ghi riêng giá đất và giá nhà: so tổng giá hợp đồng với tổng giá trị theo giá nhà nước. "+
			"Khi hợp đồng ghi riêng, cơ quan thuế so từng phần nên số có thể khác.")
	}
	a = append(a,
		"Cùng một giá tính cho lệ phí trước bạ và thuế TNCN; cơ quan thuế xác định giá tính theo hồ sơ thực tế.",
		"Chưa xét các trường hợp miễn thuế TNCN hoặc miễn lệ phí trước bạ (ví dụ chuyển nhượng giữa vợ chồng, cha mẹ và con, anh chị em ruột; nhà ở, đất ở duy nhất): kiểm tra riêng trong văn bản hiện hành.",
		"Chỉ áp dụng cho chuyển nhượng, mua bán; nhận thừa kế, quà tặng là bất động sản có cách tính thuế TNCN khác.",
		TransferNotIncluded,
	)
	return a
}

// Render is the report the model reads and the answer block.
func (c *TransferCosts) Render() string {
	in := c.In
	var b strings.Builder
	b.WriteString("Chi phí sang tên khi chuyển nhượng nhà, đất (lệ phí trước bạ và thuế TNCN)\n")
	row := func(k, v string) { fmt.Fprintf(&b, "- %s: %s\n", k, v) }
	row("Giá trên hợp đồng", FormatVND(in.ContractPrice))
	if c.Split {
		row("Trong đó giá đất / giá nhà trên hợp đồng", FormatVND(*in.ContractLand)+" / "+FormatVND(*in.ContractHouse))
	}
	row("Giá trị đất theo bảng giá ("+FormatNumber(in.LandArea)+" m² × "+FormatVND(in.LandUnitPrice)+"/m²)", FormatVND(c.LandState))
	row("Giá trị nhà theo giá Ủy ban nhân dân cấp tỉnh", FormatVND(in.HouseValue))
	row("Tổng giá trị theo giá nhà nước", FormatVND(c.StateValue))
	row("Giá tính lệ phí trước bạ và thuế TNCN", FormatVND(c.Base))
	row("Lệ phí trước bạ ("+FormatPercent(in.FeeRatio/100)+" × giá tính)", FormatVND(c.Fee))
	row("Thuế TNCN ("+FormatPercent(in.PITRate/100)+" × giá tính)", FormatVND(c.PIT))
	row("Tổng lệ phí trước bạ + thuế TNCN", FormatVND(c.Total))
	fmt.Fprintf(&b, "\nĐọc kết quả: %s\n", c.Reading())
	b.WriteString("\nGiả định:\n")
	for _, a := range c.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}

// Reading says which price the base came from, in words.
func (c *TransferCosts) Reading() string {
	switch {
	case c.ContractUse:
		return "giá trên hợp đồng không thấp hơn giá theo bảng giá nhà nước, nên lệ phí trước bạ và thuế TNCN tính trên giá hợp đồng."
	case c.Split:
		return "có phần giá trên hợp đồng thấp hơn giá nhà nước, nên phần đó tính theo giá nhà nước; giá tính cao hơn giá hợp đồng."
	default:
		return "giá trên hợp đồng thấp hơn giá theo bảng giá nhà nước, nên lệ phí trước bạ và thuế TNCN tính trên giá nhà nước, không tính trên giá hợp đồng."
	}
}

// TransferFormulas maps each transfer formula id to its pure implementation
// (variable names of formulas.yaml; rates in percent).
func TransferFormulas() map[string]func(map[string]float64) (map[string]float64, error) {
	base := func(in map[string]float64, fee, pit float64) (*TransferCosts, error) {
		v, err := need(in, "gia_hop_dong", "dien_tich_dat", "don_gia_dat_bang_gia", "gia_tri_nha_theo_ubnd")
		if err != nil {
			return nil, err
		}
		return CalculateTransferCosts(TransferInput{ContractPrice: v[0], LandArea: v[1], LandUnitPrice: v[2], HouseValue: v[3],
			FeeRatio: fee, PITRate: pit})
	}
	return map[string]func(map[string]float64) (map[string]float64, error){
		FormulaTransferBase: func(in map[string]float64) (map[string]float64, error) {
			// the rates are not read by this formula; any valid value passes
			c, err := base(in, 1, 1)
			if err != nil {
				return nil, err
			}
			return map[string]float64{"gia_tinh": c.Base}, nil
		},
		FormulaRegistration: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "gia_tinh", "ty_le_le_phi_truoc_ba")
			if err != nil {
				return nil, err
			}
			if !finite(v[0]) || v[0] <= 0 || v[0] > maxAmount {
				return nil, errors.New("Giá tính phải là số đồng lớn hơn 0")
			}
			r, err := percentRate("Tỷ lệ lệ phí trước bạ", v[1])
			if err != nil {
				return nil, err
			}
			return map[string]float64{"le_phi_truoc_ba": v[0] * r}, nil
		},
		FormulaTransferPIT: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "gia_tinh", "thue_suat_tncn")
			if err != nil {
				return nil, err
			}
			if !finite(v[0]) || v[0] <= 0 || v[0] > maxAmount {
				return nil, errors.New("Giá tính phải là số đồng lớn hơn 0")
			}
			r, err := percentRate("Thuế suất thuế TNCN", v[1])
			if err != nil {
				return nil, err
			}
			return map[string]float64{"thue_tncn": v[0] * r}, nil
		},
		FormulaTransferTotal: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "ty_le_le_phi_truoc_ba", "thue_suat_tncn")
			if err != nil {
				return nil, err
			}
			c, err := base(in, v[0], v[1])
			if err != nil {
				return nil, err
			}
			return map[string]float64{"gia_tinh": c.Base, "le_phi_truoc_ba": c.Fee, "thue_tncn": c.PIT, "tong_chi_phi": c.Total}, nil
		},
	}
}

// percentRate checks a rate given in PERCENT (0 < x < 100). A value under
// 0,05 is a fraction typed for a percent (0.005 for 0,5 %): no rate of
// these formulas is that small.
func percentRate(name string, percent float64) (float64, error) {
	switch {
	case !finite(percent) || percent <= 0:
		return 0, fmt.Errorf("%s phải lớn hơn 0", name)
	case percent >= 100:
		return 0, fmt.Errorf("%s ghi theo PHẦN TRĂM, phải nhỏ hơn 100 (ví dụ 0.5 cho 0,5%%)", name)
	case percent < 0.05:
		return 0, fmt.Errorf("%s ghi theo PHẦN TRĂM (0.5 cho 0,5%%, 2 cho 2%%); %v quá nhỏ", name, percent)
	}
	return percent / 100, nil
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

// FormatVND writes an amount rounded to the đồng with dots between
// thousands: 1200000000 → "1.200.000.000 đ".
func FormatVND(amount float64) string {
	return FormatNumber(math.Round(amount)) + " đ"
}

// FormatNumber writes a number with dots between thousands and, if it has
// a fraction, a decimal comma with up to two digits: 125.5 → "125,5".
func FormatNumber(v float64) string {
	neg := v < 0
	s := strconv.FormatFloat(math.Abs(v), 'f', 2, 64)
	whole, frac, _ := strings.Cut(s, ".")
	frac = strings.TrimRight(frac, "0")
	var b strings.Builder
	if neg && (whole != "0" || frac != "") {
		b.WriteByte('-')
	}
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	if frac != "" {
		b.WriteString("," + frac)
	}
	return b.String()
}

// FormatPercent writes a fraction as a percentage with a decimal comma,
// up to two decimals (0.005 → "0,5%").
func FormatPercent(fraction float64) string {
	s := strconv.FormatFloat(fraction*100, 'f', 2, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return strings.Replace(s, ".", ",", 1) + "%"
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
