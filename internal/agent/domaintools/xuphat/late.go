package xuphat

import (
	"errors"
	"fmt"
	"strings"
)

// maxLateDays bounds so_ngay_cham: ten years of delay is far past any
// enforcement; more is a typo.
const maxLateDays = 3650

// LateInput is the unpaid fine, the daily rate looked up in the Luật
// (percent), and the number of late days counted by the caller.
type LateInput struct {
	Unpaid    float64 // so_tien_chua_nop, đồng
	DailyRate float64 // ty_le_moi_ngay, PERCENT per day: 0.05 means 0,05 %
	Days      int     // so_ngay_cham
}

// LatePayment is the result.
type LatePayment struct {
	In          LateInput
	PerDay      float64 // tien_cham_nop_moi_ngay
	Surcharge   float64 // tien_cham_nop
	Total       float64 // tong_phai_nop
	Reading     string
	Assumptions []string
}

// CalculateLatePayment applies khoản 1 Điều 78 Luật Xử lý vi phạm hành
// chính (as amended): each late day adds the daily rate of the unpaid fine.
func CalculateLatePayment(in LateInput) (*LatePayment, error) {
	switch {
	case !finite(in.Unpaid) || in.Unpaid <= 0:
		return nil, errors.New("Số tiền phạt chưa nộp phải lớn hơn 0")
	case in.Unpaid > maxAmount:
		return nil, fmt.Errorf("Số tiền phạt vượt giới hạn %s; kiểm tra lại đơn vị (đồng)", FormatVND(maxAmount))
	case !finite(in.DailyRate) || in.DailyRate <= 0 || in.DailyRate >= 100:
		return nil, errors.New("Tỷ lệ mỗi ngày ghi theo phần trăm, lớn hơn 0 và nhỏ hơn 100 (ví dụ 0.05 cho 0,05%)")
	case in.Days < 1 || in.Days > maxLateDays:
		return nil, fmt.Errorf("Số ngày chậm nộp phải là số nguyên từ 1 đến %d", maxLateDays)
	}
	out := &LatePayment{In: in}
	out.PerDay = in.Unpaid * in.DailyRate / 100
	out.Surcharge = out.PerDay * float64(in.Days)
	out.Total = in.Unpaid + out.Surcharge
	out.Reading = fmt.Sprintf("Chậm %d ngày, mỗi ngày %s → tiền chậm nộp %s; tổng tiền phạt và tiền chậm nộp %s.",
		in.Days, FormatVND(out.PerDay), FormatVND(out.Surcharge), FormatVND(out.Total))
	out.Assumptions = []string{
		"Số tiền phạt chưa nộp " + FormatVND(in.Unpaid) + " lấy theo quyết định xử phạt người hỏi cung cấp, chưa được kiểm tra.",
		"Tỷ lệ " + formatNumber(in.DailyRate) + "% mỗi ngày là tham số đầu vào; phải đối chiếu khoản 1 Điều 78 Luật Xử lý vi phạm hành chính hiện hành.",
		fmt.Sprintf("Số ngày chậm nộp %d do người hỏi hoặc trợ lý đếm: tính từ ngày kế tiếp hết thời hạn thi hành quyết định; thời gian xem xét hoãn, giảm, miễn hoặc nộp nhiều lần không tính là chậm nộp — công cụ không đếm ngày.", in.Days),
		"Số chính thức do cơ quan thu tiền phạt tính theo quyết định xử phạt; kết quả này để đối chiếu.",
	}
	return out, nil
}

// Render is the report the model reads and the answer block.
func (l *LatePayment) Render() string {
	var b strings.Builder
	b.WriteString("Tiền chậm nộp phạt vi phạm hành chính\n")
	for _, row := range [][2]string{
		{"Số tiền phạt chưa nộp", FormatVND(l.In.Unpaid)},
		{"Tỷ lệ mỗi ngày", formatNumber(l.In.DailyRate) + "%"},
		{"Số ngày chậm nộp", fmt.Sprintf("%d", l.In.Days)},
		{"Tiền chậm nộp mỗi ngày", FormatVND(l.PerDay)},
		{"Tiền chậm nộp", FormatVND(l.Surcharge)},
		{"Tổng phải nộp (tiền phạt + chậm nộp)", FormatVND(l.Total)},
	} {
		fmt.Fprintf(&b, "- %s: %s\n", row[0], row[1])
	}
	fmt.Fprintf(&b, "\nĐọc kết quả: %s\n", l.Reading)
	b.WriteString("\nGiả định:\n")
	for _, a := range l.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}
