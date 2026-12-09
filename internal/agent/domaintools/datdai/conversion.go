package datdai

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// ToolConversionFee is the agent tool that runs the conversion formulas.
const ToolConversionFee = "calculate_land_use_fee_on_conversion"

// Formula ids of the conversion tool, as written in formulas.yaml.
const (
	FormulaConversionGeneral = "tien_su_dung_dat_chuyen_muc_dich"
	FormulaConversionGarden  = "tien_su_dung_dat_vuon_ao_cung_thua"
)

// The two cases the tool models (truong_hop). Every other origin of the
// land (leased land, non-agricultural land with a term, …) is computed
// with a remaining-term formula the tool does not model and is refused.
const (
	// CaseAgricultural: agricultural land allocated without a land use fee
	// (or bought from someone it was so allocated to) converted to
	// residential land; the fee is the full difference.
	CaseAgricultural = "dat_nong_nghiep_duoc_giao_khong_thu_tien"
	// CaseGarden: garden, pond or agricultural land in the same plot as
	// residential land (or split from it as the law describes) converted
	// to residential land; the difference is charged by tiers of the
	// residential land quota.
	CaseGarden = "vuon_ao_cung_thua_co_dat_o"
)

// ConversionNotIncluded is what the conversion calculation leaves out.
const ConversionNotIncluded = "Chưa tính miễn, giảm tiền sử dụng đất, ghi nợ, tiền chậm nộp, lệ phí trước bạ và các phí, lệ phí khi làm thủ tục."

// ConversionInput are the figures of a conversion to residential land. The
// area comes from the user or the papers; land prices, the quota and the
// tier ratios come from the province's documents found in the knowledge
// base. No legal parameter has a default.
type ConversionInput struct {
	// Case is CaseAgricultural or CaseGarden (truong_hop).
	Case string
	// Area is the converted area, m² (dien_tich).
	Area float64
	// PriceAfter is the residential land price per m² (bảng giá đất ×
	// hệ số điều chỉnh if any), đồng/m² (gia_dat_sau).
	PriceAfter float64
	// PriceBefore is the agricultural land price per m² of the same kind
	// and place, đồng/m² (gia_dat_truoc).
	PriceBefore float64
	// Quota is the residential land allocation quota of the province, m²
	// (han_muc_giao_dat_o); CaseGarden only.
	Quota *float64
	// Tier ratios in PERCENT of the difference (CaseGarden only): within
	// the quota, above it up to one more quota, beyond that
	// (ty_le_trong_han_muc, ty_le_vuot_khong_qua_mot_lan,
	// ty_le_vuot_qua_mot_lan).
	RatioWithin, RatioUpToOnce, RatioBeyond *float64
}

// ConversionFee is the result.
type ConversionFee struct {
	In          ConversionInput
	UnitDiff    float64 // gia_dat_sau − gia_dat_truoc, đồng/m²
	FeeAfter    float64 // dien_tich × gia_dat_sau
	FeeBefore   float64 // dien_tich × gia_dat_truoc
	Zero        bool    // price after ≤ price before: the fee is 0
	AreaWithin  float64 // CaseGarden tiers, m²
	AreaUpTo    float64
	AreaBeyond  float64
	FeeWithin   float64
	FeeUpTo     float64
	FeeBeyond   float64
	Fee         float64 // tien_su_dung_dat
	Assumptions []string
}

// CalculateConversionFee computes the land use fee of a conversion to
// residential land for one of the two modelled cases.
func CalculateConversionFee(in ConversionInput) (*ConversionFee, error) {
	switch {
	case in.Case != CaseAgricultural && in.Case != CaseGarden:
		return nil, fmt.Errorf("truong_hop phải là %q hoặc %q; các nguồn gốc đất khác (đất thuê, đất phi nông nghiệp có thời hạn, …) tính theo thời hạn còn lại, công cụ không tính — tra Nghị định 103/2024/NĐ-CP trong kho tri thức",
			CaseAgricultural, CaseGarden)
	case !finite(in.Area) || in.Area <= 0 || in.Area > maxArea:
		return nil, errors.New("Diện tích chuyển mục đích phải là số m² lớn hơn 0")
	case !finite(in.PriceAfter) || in.PriceAfter <= 0 || in.PriceAfter > maxAmount:
		return nil, errors.New("Giá đất ở phải là số đồng/m² lớn hơn 0 (ví dụ 5 triệu = 5000000)")
	case !finite(in.PriceBefore) || in.PriceBefore < 0 || in.PriceBefore > maxAmount:
		return nil, errors.New("Giá đất trước khi chuyển mục đích phải là số đồng/m² không âm")
	}
	out := &ConversionFee{In: in, UnitDiff: in.PriceAfter - in.PriceBefore,
		FeeAfter: in.Area * in.PriceAfter, FeeBefore: in.Area * in.PriceBefore}
	if out.FeeAfter > maxAmount {
		return nil, errors.New("Diện tích × giá đất vượt giới hạn; kiểm tra lại đơn vị (m², đồng/m²)")
	}
	out.Zero = out.UnitDiff <= 0

	switch in.Case {
	case CaseAgricultural:
		if in.Quota != nil || in.RatioWithin != nil || in.RatioUpToOnce != nil || in.RatioBeyond != nil {
			return nil, fmt.Errorf("Trường hợp %q tính 100%% chênh lệch: không dùng hạn mức và tỷ lệ theo bậc", CaseAgricultural)
		}
		if !out.Zero {
			out.Fee = out.FeeAfter - out.FeeBefore
		}
	case CaseGarden:
		if in.Quota == nil || in.RatioWithin == nil || in.RatioUpToOnce == nil || in.RatioBeyond == nil {
			return nil, errors.New("Trường hợp vườn, ao cùng thửa có đất ở cần han_muc_giao_dat_o (m², hạn mức giao đất ở của tỉnh) và ba tỷ lệ ty_le_trong_han_muc, ty_le_vuot_khong_qua_mot_lan, ty_le_vuot_qua_mot_lan (phần trăm của chênh lệch) tra trong kho tri thức")
		}
		q := *in.Quota
		if !finite(q) || q <= 0 || q > maxArea {
			return nil, errors.New("Hạn mức giao đất ở phải là số m² lớn hơn 0")
		}
		within, err := tierRatio("ty_le_trong_han_muc", *in.RatioWithin)
		if err != nil {
			return nil, err
		}
		upTo, err := tierRatio("ty_le_vuot_khong_qua_mot_lan", *in.RatioUpToOnce)
		if err != nil {
			return nil, err
		}
		beyond, err := tierRatio("ty_le_vuot_qua_mot_lan", *in.RatioBeyond)
		if err != nil {
			return nil, err
		}
		out.AreaWithin = math.Min(in.Area, q)
		out.AreaUpTo = math.Min(math.Max(in.Area-q, 0), q)
		out.AreaBeyond = math.Max(in.Area-2*q, 0)
		if !out.Zero {
			out.FeeWithin = out.AreaWithin * out.UnitDiff * within
			out.FeeUpTo = out.AreaUpTo * out.UnitDiff * upTo
			out.FeeBeyond = out.AreaBeyond * out.UnitDiff * beyond
			out.Fee = out.FeeWithin + out.FeeUpTo + out.FeeBeyond
		}
	}
	out.Assumptions = conversionAssumptions(out)
	return out, nil
}

// tierRatio checks a tier ratio in PERCENT of the difference (0 < x ≤ 100;
// the full difference is 100). Under 1 is a fraction typed for a percent.
func tierRatio(name string, percent float64) (float64, error) {
	if !finite(percent) || percent < 1 || percent > 100 {
		return 0, fmt.Errorf("%s ghi theo PHẦN TRĂM của chênh lệch, từ 1 đến 100 (ví dụ 50 cho 50%%)", name)
	}
	return percent / 100, nil
}

func conversionAssumptions(c *ConversionFee) []string {
	in := c.In
	a := []string{
		"Diện tích chuyển mục đích " + FormatNumber(in.Area) + " m² là số người hỏi cung cấp; diện tích tính tiền là diện tích ghi trên quyết định cho phép chuyển mục đích.",
		"Giá đất ở " + FormatVND(in.PriceAfter) + "/m² và giá đất trước khi chuyển " + FormatVND(in.PriceBefore) +
			"/m² là giá tra trong bảng giá đất (và hệ số điều chỉnh giá đất nếu có) của tỉnh tại thời điểm có quyết định cho phép chuyển mục đích; phải đối chiếu lại khi có quyết định.",
	}
	switch in.Case {
	case CaseAgricultural:
		a = append(a, "Trường hợp tính: đất nông nghiệp được Nhà nước giao không thu tiền sử dụng đất (hoặc nhận chuyển nhượng hợp pháp loại đất này) chuyển sang đất ở; tiền sử dụng đất bằng chênh lệch giữa tiền đất sau và tiền đất trước khi chuyển.")
	case CaseGarden:
		a = append(a,
			"Trường hợp tính: đất vườn, ao, đất nông nghiệp trong cùng thửa có đất ở (hoặc tách ra từ thửa đó theo luật) chuyển sang đất ở; hạn mức giao đất ở "+
				FormatNumber(*in.Quota)+" m² và các tỷ lệ "+FormatPercent(*in.RatioWithin/100)+" / "+FormatPercent(*in.RatioUpToOnce/100)+" / "+
				FormatPercent(*in.RatioBeyond/100)+" là tham số tra trong văn bản (hạn mức theo quy định của tỉnh).",
			"Cách tính theo bậc chỉ áp dụng một lần cho một hộ gia đình, cá nhân, trên một thửa đất họ chọn; lần chuyển mục đích sau tính đủ chênh lệch (dùng trường hợp đất nông nghiệp với toàn bộ chênh lệch).")
	}
	a = append(a,
		"Không tính các nguồn gốc đất khác (đất thuê trả tiền một lần, đất phi nông nghiệp có thời hạn, đất phi nông nghiệp không phải đất ở): công thức có thời hạn sử dụng còn lại, tra văn bản.",
		"Cơ quan thuế tính số phải nộp chính thức theo Phiếu chuyển thông tin.",
		ConversionNotIncluded,
	)
	return a
}

// Render is the report the model reads and the answer block.
func (c *ConversionFee) Render() string {
	in := c.In
	var b strings.Builder
	b.WriteString("Tiền sử dụng đất khi chuyển mục đích sang đất ở (hộ gia đình, cá nhân)\n")
	row := func(k, v string) { fmt.Fprintf(&b, "- %s: %s\n", k, v) }
	row("Diện tích chuyển mục đích", FormatNumber(in.Area)+" m²")
	row("Giá đất ở / giá đất trước khi chuyển", FormatVND(in.PriceAfter)+"/m² / "+FormatVND(in.PriceBefore)+"/m²")
	row("Chênh lệch giá trên mỗi m²", FormatVND(c.UnitDiff))
	if in.Case == CaseAgricultural {
		row("Tiền đất sau khi chuyển (diện tích × giá đất ở)", FormatVND(c.FeeAfter))
		row("Tiền đất trước khi chuyển (diện tích × giá đất trước)", FormatVND(c.FeeBefore))
	} else {
		row("Hạn mức giao đất ở", FormatNumber(*in.Quota)+" m²")
		row("Trong hạn mức: "+FormatNumber(c.AreaWithin)+" m² × chênh lệch × "+FormatPercent(*in.RatioWithin/100), FormatVND(c.FeeWithin))
		row("Vượt hạn mức, không quá một lần hạn mức: "+FormatNumber(c.AreaUpTo)+" m² × chênh lệch × "+FormatPercent(*in.RatioUpToOnce/100), FormatVND(c.FeeUpTo))
		row("Vượt quá một lần hạn mức: "+FormatNumber(c.AreaBeyond)+" m² × chênh lệch × "+FormatPercent(*in.RatioBeyond/100), FormatVND(c.FeeBeyond))
	}
	row("Tiền sử dụng đất phải nộp (trước miễn, giảm)", FormatVND(c.Fee))
	fmt.Fprintf(&b, "\nĐọc kết quả: %s\n", c.Reading())
	b.WriteString("\nGiả định:\n")
	for _, a := range c.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}

// Reading states the result in words.
func (c *ConversionFee) Reading() string {
	switch {
	case c.Zero:
		return "giá đất ở không cao hơn giá đất trước khi chuyển, nên tiền sử dụng đất bằng không."
	case c.In.Case == CaseGarden:
		return "tiền sử dụng đất là tổng ba bậc theo hạn mức giao đất ở; chưa trừ miễn, giảm (nếu có)."
	default:
		return "tiền sử dụng đất bằng toàn bộ chênh lệch giữa tiền đất ở và tiền đất trước khi chuyển; chưa trừ miễn, giảm (nếu có)."
	}
}

// ConversionFormulas maps each conversion formula id to its pure
// implementation (variable names of formulas.yaml).
func ConversionFormulas() map[string]func(map[string]float64) (map[string]float64, error) {
	return map[string]func(map[string]float64) (map[string]float64, error){
		FormulaConversionGeneral: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "dien_tich", "gia_dat_sau", "gia_dat_truoc")
			if err != nil {
				return nil, err
			}
			c, err := CalculateConversionFee(ConversionInput{Case: CaseAgricultural, Area: v[0], PriceAfter: v[1], PriceBefore: v[2]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_su_dung_dat": c.Fee}, nil
		},
		FormulaConversionGarden: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "dien_tich", "gia_dat_sau", "gia_dat_truoc", "han_muc_giao_dat_o",
				"ty_le_trong_han_muc", "ty_le_vuot_khong_qua_mot_lan", "ty_le_vuot_qua_mot_lan")
			if err != nil {
				return nil, err
			}
			c, err := CalculateConversionFee(ConversionInput{Case: CaseGarden, Area: v[0], PriceAfter: v[1], PriceBefore: v[2],
				Quota: &v[3], RatioWithin: &v[4], RatioUpToOnce: &v[5], RatioBeyond: &v[6]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_trong_han_muc": c.FeeWithin, "tien_vuot_khong_qua_mot_lan": c.FeeUpTo,
				"tien_vuot_qua_mot_lan": c.FeeBeyond, "tien_su_dung_dat": c.Fee}, nil
		},
	}
}
