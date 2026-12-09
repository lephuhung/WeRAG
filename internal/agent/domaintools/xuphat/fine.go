// Package xuphat holds the fixed-formula calculations of the xu-phat-vphc
// domain pack (docs/domain-pack-standard.md §4.1): the fine within a
// statutory frame and the late-payment surcharge.
//
// Everything here is a pure function: no I/O, no network, no database, no
// files, and no default for any legal parameter (the coefficient between
// individual and organisation, the daily late-payment rate). The caller —
// the agent tools in internal/agent/tools — only parses the model's
// arguments and renders the result.
package xuphat

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// maxAmount bounds every amount: far above any frame a decree sets, low
// enough that a misplaced exponent is refused instead of printed.
const maxAmount = 1e13

// maxCircumstances bounds the counts of mitigating and aggravating
// circumstances; the lists of the Luật have about a dozen items each.
const maxCircumstances = 50

// maxSubjectFactor bounds he_so_doi_tuong: decrees convert the frame
// between individual and organisation by a small factor.
const maxSubjectFactor = 10

// Subjects the frame is applied to (doi_tuong of the tool).
const (
	SubjectIndividual   = "ca_nhan"
	SubjectOrganisation = "to_chuc"
)

// FineInput is the frame as written in the sanctioning decree, the factor
// that converts it to the subject fined, and the counted circumstances.
type FineInput struct {
	// Min and Max are the frame (khung tiền phạt) as the decree writes it,
	// in đồng (muc_toi_thieu, muc_toi_da).
	Min, Max float64
	// SubjectFactor (he_so_doi_tuong) converts the written frame to the
	// subject fined: 1 when the decree writes the frame for that subject,
	// otherwise the coefficient the decree or the Luật fixes (looked up,
	// never assumed here).
	SubjectFactor float64
	// Mitigating and Aggravating are the counts of circumstances found
	// (so_tinh_tiet_giam_nhe, so_tinh_tiet_tang_nang).
	Mitigating, Aggravating int
	// Subject is SubjectIndividual or SubjectOrganisation, for the report.
	Subject string
}

// FineLevel is the result. When Fixed, the fine is Lower (= Upper); else
// the fine lies strictly between Lower and Upper and the officer decides.
type FineLevel struct {
	In          FineInput
	FrameMin    float64 // khung_toi_thieu = muc_toi_thieu × he_so_doi_tuong
	FrameMax    float64 // khung_toi_da = muc_toi_da × he_so_doi_tuong
	Average     float64 // muc_trung_binh
	Net         int     // tinh_tiet_rong = tăng nặng − giảm nhẹ (after offsetting)
	Lower       float64 // muc_duoi
	Upper       float64 // muc_tren
	Fixed       bool    // co_dinh
	Reading     string
	ToDecide    []string
	Assumptions []string
}

// CalculateFineLevel applies the rule of Điều 23 khoản 4 Luật Xử lý vi
// phạm hành chính and Điều 9 khoản 1 Nghị định 118/2021/NĐ-CP as amended
// (one mitigating circumstance offsets one aggravating one; none left: the
// average; one left: strictly between the average and the bound on its
// side; two or more: the bound itself).
func CalculateFineLevel(in FineInput) (*FineLevel, error) {
	switch {
	case !finite(in.Min) || in.Min <= 0:
		return nil, errors.New("Mức tối thiểu của khung phải lớn hơn 0")
	case !finite(in.Max) || in.Max <= in.Min:
		return nil, errors.New("Mức tối đa của khung phải lớn hơn mức tối thiểu")
	case in.Max > maxAmount:
		return nil, fmt.Errorf("Mức tối đa vượt giới hạn %s; kiểm tra lại đơn vị (đồng)", FormatVND(maxAmount))
	case !finite(in.SubjectFactor) || in.SubjectFactor <= 0 || in.SubjectFactor > maxSubjectFactor:
		return nil, fmt.Errorf("Hệ số đối tượng phải lớn hơn 0 và không quá %d (1 khi khung đã ghi cho đúng đối tượng bị phạt)", maxSubjectFactor)
	case in.Mitigating < 0 || in.Aggravating < 0 || in.Mitigating > maxCircumstances || in.Aggravating > maxCircumstances:
		return nil, fmt.Errorf("Số tình tiết phải là số nguyên từ 0 đến %d", maxCircumstances)
	case in.Subject != SubjectIndividual && in.Subject != SubjectOrganisation:
		return nil, errors.New("Đối tượng bị phạt phải là ca_nhan hoặc to_chuc")
	}
	out := &FineLevel{In: in, FrameMin: in.Min * in.SubjectFactor, FrameMax: in.Max * in.SubjectFactor}
	out.Average = (out.FrameMin + out.FrameMax) / 2
	out.Net = in.Aggravating - in.Mitigating
	avg, lo, hi := FormatVND(out.Average), FormatVND(out.FrameMin), FormatVND(out.FrameMax)
	switch {
	case out.Net == 0:
		out.Lower, out.Upper, out.Fixed = out.Average, out.Average, true
		if in.Mitigating == 0 {
			out.Reading = "Không có tình tiết giảm nhẹ, tăng nặng → mức phạt là mức trung bình của khung: " + avg + "."
		} else {
			out.Reading = "Tình tiết giảm nhẹ và tăng nặng giảm trừ hết cho nhau → mức phạt là mức trung bình của khung: " + avg + "."
		}
	case out.Net <= -2:
		out.Lower, out.Upper, out.Fixed = out.FrameMin, out.FrameMin, true
		out.Reading = fmt.Sprintf("Còn %d tình tiết giảm nhẹ sau khi giảm trừ → áp dụng mức tối thiểu của khung: %s.", -out.Net, lo)
	case out.Net == -1:
		out.Lower, out.Upper = out.FrameMin, out.Average
		out.Reading = "Còn 01 tình tiết giảm nhẹ sau khi giảm trừ → mức phạt từ trên " + lo + " đến dưới " + avg +
			" (trên mức tối thiểu, dưới mức trung bình); người có thẩm quyền quyết định mức cụ thể."
	case out.Net == 1:
		out.Lower, out.Upper = out.Average, out.FrameMax
		out.Reading = "Còn 01 tình tiết tăng nặng sau khi giảm trừ → mức phạt từ trên " + avg + " đến dưới " + hi +
			" (trên mức trung bình, dưới mức tối đa); người có thẩm quyền quyết định mức cụ thể."
	default:
		out.Lower, out.Upper, out.Fixed = out.FrameMax, out.FrameMax, true
		out.Reading = fmt.Sprintf("Còn %d tình tiết tăng nặng sau khi giảm trừ → áp dụng mức tối đa của khung: %s.", out.Net, hi)
	}
	out.ToDecide = []string{
		"Hành vi, điểm/khoản/điều và khung tiền phạt đúng của nghị định xử phạt hiện hành (đã tra, không do công cụ kiểm tra).",
		"Từng tình tiết giảm nhẹ, tăng nặng có thuộc danh mục của Luật Xử lý vi phạm hành chính và nghị định hay không; tình tiết đã là hành vi vi phạm thì không tính là tăng nặng.",
		"Nghị định xử phạt của lĩnh vực có quy định riêng cách xác định mức phạt khi có tình tiết hay không — nếu có thì áp dụng quy định đó thay cho kết quả này.",
	}
	if !out.Fixed {
		out.ToDecide = append(out.ToDecide, "Mức cụ thể trong khoảng trên, do người có thẩm quyền xử phạt quyết định.")
	}
	out.ToDecide = append(out.ToDecide, "Thẩm quyền xử phạt của chức danh với mức này, hình thức xử phạt bổ sung và biện pháp khắc phục hậu quả (nếu có).")
	subject := "cá nhân"
	if in.Subject == SubjectOrganisation {
		subject = "tổ chức"
	}
	out.Assumptions = []string{
		"Khung " + FormatVND(in.Min) + " – " + FormatVND(in.Max) + " là khung người hỏi hoặc trợ lý tra trong nghị định; công cụ không kiểm tra điểm, khoản, điều.",
		"Đối tượng bị phạt: " + subject + "; hệ số đối tượng " + formatNumber(in.SubjectFactor) +
			" là tham số đầu vào (1 khi nghị định ghi khung cho đúng đối tượng này), phải đối chiếu điều quy định mức phạt đối với cá nhân, tổ chức của nghị định.",
		fmt.Sprintf("Số tình tiết giảm nhẹ %d, tăng nặng %d là số được đếm trước khi gọi công cụ; mỗi tình tiết giảm nhẹ giảm trừ một tình tiết tăng nặng.", in.Mitigating, in.Aggravating),
		"Chỉ tính một hành vi; nhiều hành vi thì xử phạt từng hành vi, mỗi hành vi một lần tính.",
	}
	return out, nil
}

// Render is the report the model reads and the answer block.
func (f *FineLevel) Render() string {
	var b strings.Builder
	b.WriteString("Mức phạt tiền trong khung (một hành vi)\n")
	rows := [][2]string{
		{"Khung theo nghị định", FormatVND(f.In.Min) + " – " + FormatVND(f.In.Max)},
		{"Hệ số đối tượng", formatNumber(f.In.SubjectFactor)},
		{"Khung áp dụng cho đối tượng", FormatVND(f.FrameMin) + " – " + FormatVND(f.FrameMax)},
		{"Mức trung bình của khung", FormatVND(f.Average)},
		{"Tình tiết giảm nhẹ / tăng nặng", fmt.Sprintf("%d / %d", f.In.Mitigating, f.In.Aggravating)},
	}
	if f.Fixed {
		rows = append(rows, [2]string{"Mức phạt theo nguyên tắc", FormatVND(f.Lower)})
	} else {
		rows = append(rows, [2]string{"Khoảng còn được chọn", "trên " + FormatVND(f.Lower) + " và dưới " + FormatVND(f.Upper)})
	}
	for _, row := range rows {
		fmt.Fprintf(&b, "- %s: %s\n", row[0], row[1])
	}
	fmt.Fprintf(&b, "\nĐọc kết quả: %s\n", f.Reading)
	b.WriteString("\nNgười có thẩm quyền còn phải xác định:\n")
	for _, d := range f.ToDecide {
		fmt.Fprintf(&b, "- %s\n", d)
	}
	b.WriteString("\nGiả định:\n")
	for _, a := range f.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}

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

// formatNumber writes a plain number with a decimal comma and no trailing
// zeros (2 → "2", 0.5 → "0,5", 0.05 → "0,05").
func formatNumber(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	return strings.Replace(s, ".", ",", 1)
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
