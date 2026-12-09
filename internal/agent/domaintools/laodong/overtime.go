package laodong

import (
	"errors"
	"fmt"
	"strings"
)

// ToolOvertimePay is the agent tool that runs the overtime formulas.
const ToolOvertimePay = "calculate_overtime_pay"

// Overtime formula ids, as written in domain-packs/lao-dong-bhxh/formulas.yaml.
const (
	FormulaHourlyWage    = "tien_luong_gio_thuc_tra"
	FormulaOvertime      = "tien_luong_lam_them_gio"
	FormulaNightWork     = "tien_luong_tra_them_ban_dem"
	FormulaNightOvertime = "tien_luong_lam_them_gio_ban_dem"
)

// maxHours bounds every hour count of one calculation (a month has at most
// 744 hours).
const maxHours = 1000

// Day types of the overtime rate, for the report only: the rate itself is
// an input (OvertimeInput.OvertimeRate), looked up for this day type.
var DayTypes = map[string]string{
	"ngay_thuong":         "ngày thường",
	"ngay_nghi_hang_tuan": "ngày nghỉ hằng tuần",
	"ngay_le_tet":         "ngày nghỉ lễ, tết, ngày nghỉ có hưởng lương",
}

// OvertimeInput is one calculation for ONE day type. The hourly wage comes
// from the user (directly, or as the period's pay and actual working
// hours); every rate comes from the documents found in the knowledge base.
type OvertimeInput struct {
	// DayType is a key of DayTypes.
	DayType string
	// HourlyWage is the actual hourly wage of a normal working day, đồng
	// (tien_luong_gio). When 0, PeriodPay ÷ PeriodHours is used.
	HourlyWage float64
	// PeriodPay and PeriodHours give the hourly wage instead: the pay of the
	// month/week (without overtime, night pay, bonuses, allowances not tied
	// to the job) and the normal hours actually worked in it.
	PeriodPay, PeriodHours float64
	// OvertimeHours (daytime) and OvertimeRate in PERCENT (ty_le_lam_them,
	// e.g. 150) of the day type.
	OvertimeHours, OvertimeRate float64
	// NightHours are normal (not overtime) hours worked at night; NightRate
	// is the night-work addition in PERCENT (ty_le_lam_dem).
	NightHours float64
	NightRate  *float64
	// NightOvertimeHours are overtime hours at night. They need
	// OvertimeRate, NightRate, NightOvertimeExtra (the further addition in
	// PERCENT, ty_le_tra_them_lam_them_dem) and DaytimeRate (the day's
	// daytime hourly wage in PERCENT of the hourly wage,
	// ty_le_luong_ban_ngay).
	NightOvertimeHours              float64
	NightOvertimeExtra, DaytimeRate *float64
}

// Overtime is the result.
type Overtime struct {
	In            OvertimeInput
	HourlyWage    float64 // tien_luong_gio
	OvertimePay   float64 // tien_luong_lam_them
	NightExtra    float64 // tien_luong_tra_them_dem (addition only)
	NightOvertime float64 // tien_luong_lam_them_dem
	Total         float64 // tong_cong
	Assumptions   []string
}

// OvertimeNotIncluded is part of every assumptions block.
const OvertimeNotIncluded = "Chưa tính tiền lương của chính ngày nghỉ lễ, tết, ngày nghỉ có hưởng lương (người hưởng lương ngày), tiền lương của giờ làm việc bình thường, các khoản thuế TNCN và bảo hiểm trích từ lương; không kiểm tra giới hạn số giờ làm thêm (tra Điều 107 Bộ luật Lao động)."

// CalculateOvertime computes overtime pay (hourly wage × rate × hours), the
// night-work addition and night overtime pay (Bộ luật Lao động Điều 98,
// Nghị định 145/2020/NĐ-CP Điều 55–57).
func CalculateOvertime(in OvertimeInput) (*Overtime, error) {
	day, ok := DayTypes[in.DayType]
	if !ok {
		return nil, errors.New("loai_ngay phải là ngay_thuong, ngay_nghi_hang_tuan hoặc ngay_le_tet")
	}
	hourly := in.HourlyWage
	derived := false
	switch {
	case hourly != 0:
		if in.PeriodPay != 0 || in.PeriodHours != 0 {
			return nil, errors.New("chỉ dùng một trong hai: tien_luong_gio hoặc (tien_luong_thuc_tra và so_gio_thuc_te)")
		}
		if err := checkAmount("Tiền lương giờ", hourly, true); err != nil {
			return nil, err
		}
	default:
		if err := checkAmount("Tiền lương thực trả của kỳ", in.PeriodPay, true); err != nil {
			return nil, errors.New("cần tien_luong_gio, hoặc tien_luong_thuc_tra và so_gio_thuc_te: " + err.Error())
		}
		if !finite(in.PeriodHours) || in.PeriodHours <= 0 || in.PeriodHours > maxHours {
			return nil, fmt.Errorf("Số giờ thực tế làm việc bình thường của kỳ phải lớn hơn 0 và không quá %d", maxHours)
		}
		hourly = in.PeriodPay / in.PeriodHours
		derived = true
	}
	for _, h := range []struct {
		label string
		v     float64
	}{{"Số giờ làm thêm", in.OvertimeHours}, {"Số giờ làm việc ban đêm", in.NightHours}, {"Số giờ làm thêm vào ban đêm", in.NightOvertimeHours}} {
		if !finite(h.v) || h.v < 0 || h.v > maxHours {
			return nil, fmt.Errorf("%s phải không âm và không quá %d", h.label, maxHours)
		}
	}
	if in.OvertimeHours+in.NightHours+in.NightOvertimeHours == 0 {
		return nil, errors.New("cần ít nhất một số giờ lớn hơn 0 (so_gio_lam_them, so_gio_lam_dem hoặc so_gio_lam_them_dem)")
	}
	overtime := in.OvertimeHours > 0 || in.NightOvertimeHours > 0
	if overtime {
		// the law's overtime rates are at least 150 %; under 100 is a
		// fraction (1.5) typed for a percent
		if err := checkPercent("Tỷ lệ tiền lương làm thêm giờ", in.OvertimeRate, 100, 1000); err != nil {
			return nil, err
		}
	}
	night := in.NightHours > 0 || in.NightOvertimeHours > 0
	if night {
		if in.NightRate == nil {
			return nil, errors.New("có giờ làm ban đêm thì cần ty_le_lam_dem (tỷ lệ trả thêm khi làm việc ban đêm) tra trong kho tri thức")
		}
		if err := checkPercent("Tỷ lệ trả thêm làm việc ban đêm", *in.NightRate, 1, 100); err != nil {
			return nil, err
		}
	}
	if in.NightOvertimeHours > 0 {
		if in.NightOvertimeExtra == nil || in.DaytimeRate == nil {
			return nil, errors.New("có giờ làm thêm vào ban đêm thì cần ty_le_tra_them_lam_them_dem và ty_le_luong_ban_ngay tra trong kho tri thức")
		}
		if err := checkPercent("Tỷ lệ trả thêm khi làm thêm giờ vào ban đêm", *in.NightOvertimeExtra, 1, 100); err != nil {
			return nil, err
		}
		if err := checkPercent("Tỷ lệ tiền lương giờ vào ban ngày", *in.DaytimeRate, 100, 1000); err != nil {
			return nil, err
		}
	}

	out := &Overtime{In: in, HourlyWage: hourly}
	out.OvertimePay = hourly * in.OvertimeRate / 100 * in.OvertimeHours
	if in.NightRate != nil {
		out.NightExtra = hourly * *in.NightRate / 100 * in.NightHours
	}
	if in.NightOvertimeHours > 0 {
		perHour := hourly*in.OvertimeRate/100 + hourly**in.NightRate/100 + *in.NightOvertimeExtra/100*hourly**in.DaytimeRate/100
		out.NightOvertime = perHour * in.NightOvertimeHours
	}
	out.Total = out.OvertimePay + out.NightExtra + out.NightOvertime

	a := []string{}
	if derived {
		a = append(a, "Tiền lương giờ "+FormatVND(hourly)+" = tiền lương thực trả của kỳ "+FormatVND(in.PeriodPay)+" ÷ "+FormatNumber(in.PeriodHours)+
			" giờ làm việc bình thường thực tế (người hỏi cung cấp; tiền lương này không gồm tiền làm thêm giờ, làm đêm, thưởng, các khoản hỗ trợ không gắn với công việc).")
	} else {
		a = append(a, "Tiền lương giờ thực trả "+FormatVND(hourly)+" là số người hỏi cung cấp, chưa được kiểm tra.")
	}
	if overtime {
		a = append(a, "Tỷ lệ làm thêm giờ "+FormatPercent(in.OvertimeRate)+" áp dụng cho "+day+"; là mức tra trong văn bản (luật quy định mức ít nhất, thỏa thuận có thể cao hơn).")
	}
	if night {
		a = append(a, "Tỷ lệ trả thêm làm việc ban đêm "+FormatPercent(*in.NightRate)+" tra trong văn bản; giờ làm việc ban đêm xác định theo Điều 106 Bộ luật Lao động.")
	}
	if in.NightOvertimeHours > 0 {
		a = append(a, "Làm thêm giờ ban đêm: trả thêm "+FormatPercent(*in.NightOvertimeExtra)+" của tiền lương giờ ban ngày, lấy bằng "+FormatPercent(*in.DaytimeRate)+
			" tiền lương giờ (mức tra theo việc ban ngày của ngày đó có làm thêm hay không và loại ngày).")
	}
	a = append(a, "Một lần tính cho một loại ngày; giờ làm thêm ở loại ngày khác tính riêng.", OvertimeNotIncluded)
	out.Assumptions = a
	return out, nil
}

// Render is the report the model reads and the answer block.
func (o *Overtime) Render() string {
	in := o.In
	var b strings.Builder
	b.WriteString("Tiền lương làm thêm giờ, làm việc ban đêm (" + DayTypes[in.DayType] + ")\n")
	row := func(k, v string) { fmt.Fprintf(&b, "- %s: %s\n", k, v) }
	row("Tiền lương giờ thực trả", FormatVND(o.HourlyWage))
	if in.OvertimeHours > 0 {
		row("Tiền lương làm thêm giờ ("+FormatVND(o.HourlyWage)+" × "+FormatPercent(in.OvertimeRate)+" × "+FormatNumber(in.OvertimeHours)+" giờ)", FormatVND(o.OvertimePay))
	}
	if in.NightHours > 0 {
		row("Tiền lương trả thêm làm việc ban đêm ("+FormatVND(o.HourlyWage)+" × "+FormatPercent(*in.NightRate)+" × "+FormatNumber(in.NightHours)+" giờ)", FormatVND(o.NightExtra))
	}
	if in.NightOvertimeHours > 0 {
		row("Tiền lương làm thêm giờ vào ban đêm ("+FormatNumber(in.NightOvertimeHours)+" giờ)", FormatVND(o.NightOvertime))
	}
	row("Tổng", FormatVND(o.Total))
	b.WriteString("\nĐọc kết quả: đây là số tiền trả cho giờ làm thêm và phần trả thêm khi làm đêm theo các tỷ lệ đã nhập; tiền lương của giờ làm việc bình thường ban đêm đã nằm trong lương, chỉ phần trả thêm được tính ở đây.\n")
	b.WriteString("\nGiả định:\n")
	for _, a := range o.Assumptions {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	return b.String()
}

// OvertimeFormulas maps each overtime formula id to its pure implementation
// (variable names of formulas.yaml).
func OvertimeFormulas() map[string]func(map[string]float64) (map[string]float64, error) {
	return map[string]func(map[string]float64) (map[string]float64, error){
		FormulaHourlyWage: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "tien_luong_thuc_tra", "so_gio_thuc_te")
			if err != nil {
				return nil, err
			}
			o, err := CalculateOvertime(OvertimeInput{DayType: "ngay_thuong", PeriodPay: v[0], PeriodHours: v[1], OvertimeHours: 1, OvertimeRate: 100})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_luong_gio": o.HourlyWage}, nil
		},
		FormulaOvertime: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "tien_luong_gio", "ty_le_lam_them", "so_gio_lam_them")
			if err != nil {
				return nil, err
			}
			o, err := CalculateOvertime(OvertimeInput{DayType: "ngay_thuong", HourlyWage: v[0], OvertimeRate: v[1], OvertimeHours: v[2]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_luong_lam_them": o.OvertimePay}, nil
		},
		FormulaNightWork: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "tien_luong_gio", "ty_le_lam_dem", "so_gio_lam_dem")
			if err != nil {
				return nil, err
			}
			o, err := CalculateOvertime(OvertimeInput{DayType: "ngay_thuong", HourlyWage: v[0], NightRate: &v[1], NightHours: v[2]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_luong_tra_them_dem": o.NightExtra}, nil
		},
		FormulaNightOvertime: func(in map[string]float64) (map[string]float64, error) {
			v, err := need(in, "tien_luong_gio", "ty_le_lam_them", "ty_le_lam_dem", "ty_le_tra_them_lam_them_dem", "ty_le_luong_ban_ngay", "so_gio_lam_them_dem")
			if err != nil {
				return nil, err
			}
			o, err := CalculateOvertime(OvertimeInput{DayType: "ngay_thuong", HourlyWage: v[0], OvertimeRate: v[1], NightRate: &v[2],
				NightOvertimeExtra: &v[3], DaytimeRate: &v[4], NightOvertimeHours: v[5]})
			if err != nil {
				return nil, err
			}
			return map[string]float64{"tien_luong_lam_them_dem": o.NightOvertime}, nil
		},
	}
}
