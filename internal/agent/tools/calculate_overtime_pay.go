package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/laodong"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculateOvertimePay computes overtime and night-work pay. Fixed-
// formula tool of the lao-dong-bhxh domain pack: selectable per agent,
// never in the default allowlist.
const ToolCalculateOvertimePay = laodong.ToolOvertimePay

var calculateOvertimePayTool = BaseTool{
	name:        ToolCalculateOvertimePay,
	description: `Tính tiền lương làm thêm giờ và làm việc ban đêm cho MỘT loại ngày (ngày thường, ngày nghỉ hằng tuần, ngày lễ tết): tiền lương làm thêm = tiền lương giờ thực trả × tỷ lệ % làm thêm × số giờ; tùy chọn phần trả thêm khi làm đêm và tiền lương làm thêm giờ vào ban đêm. Trả về bảng kết quả và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Tiền lương (theo giờ, hoặc tiền lương thực trả của tháng và số giờ làm việc bình thường thực tế) và số giờ lấy từ người dùng; mọi tỷ lệ % lấy từ Bộ luật Lao động và nghị định hướng dẫn tìm được trong kho tri thức — thiếu thì hỏi hoặc tìm trước, không tự đoán. Giờ làm thêm ở nhiều loại ngày thì gọi riêng từng loại. Dùng thay cho việc tự nhân chia.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "loai_ngay": {
      "type": "string",
      "enum": ["ngay_thuong", "ngay_nghi_hang_tuan", "ngay_le_tet"],
      "description": "Loại ngày của các giờ làm thêm trong lần tính này"
    },
    "tien_luong_gio": {
      "type": "number",
      "description": "Tiền lương giờ thực trả của ngày làm việc bình thường, đơn vị đồng; bỏ trống nếu dùng tien_luong_thuc_tra và so_gio_thuc_te"
    },
    "tien_luong_thuc_tra": {
      "type": "number",
      "description": "Thay cho tien_luong_gio: tiền lương thực trả của tháng (hoặc tuần) mà người lao động làm thêm, đơn vị đồng, không gồm tiền làm thêm, làm đêm, thưởng, các khoản hỗ trợ không gắn với công việc"
    },
    "so_gio_thuc_te": {
      "type": "number",
      "description": "Đi cùng tien_luong_thuc_tra: tổng số giờ làm việc bình thường thực tế của tháng (hoặc tuần) đó, không kể giờ làm thêm"
    },
    "so_gio_lam_them": {
      "type": "number",
      "description": "Số giờ làm thêm vào ban ngày của loại ngày này (0 nếu không có)"
    },
    "ty_le_lam_them": {
      "type": "number",
      "description": "Tỷ lệ tiền lương làm thêm giờ của loại ngày này, ghi theo PHẦN TRĂM (ví dụ 150 cho 150%); bắt buộc khi có giờ làm thêm"
    },
    "so_gio_lam_dem": {
      "type": "number",
      "description": "Tùy chọn: số giờ làm việc BÌNH THƯỜNG (không phải làm thêm) vào ban đêm, để tính phần trả thêm làm đêm"
    },
    "ty_le_lam_dem": {
      "type": "number",
      "description": "Tỷ lệ trả thêm khi làm việc vào ban đêm, ghi theo PHẦN TRĂM; bắt buộc khi có giờ làm ban đêm"
    },
    "so_gio_lam_them_dem": {
      "type": "number",
      "description": "Tùy chọn: số giờ làm thêm vào ban đêm của loại ngày này"
    },
    "ty_le_tra_them_lam_them_dem": {
      "type": "number",
      "description": "Bắt buộc khi có so_gio_lam_them_dem: tỷ lệ trả thêm (PHẦN TRĂM) tính trên tiền lương giờ vào ban ngày khi làm thêm giờ vào ban đêm"
    },
    "ty_le_luong_ban_ngay": {
      "type": "number",
      "description": "Bắt buộc khi có so_gio_lam_them_dem: tiền lương giờ vào ban ngày của ngày đó, tính bằng PHẦN TRĂM tiền lương giờ thực trả (mức tra theo ngày đó ban ngày có làm thêm hay không và loại ngày)"
    }
  },
  "required": ["loai_ngay"]
}`),
}

// CalculateOvertimePayTool wraps laodong.CalculateOvertime for the agent.
type CalculateOvertimePayTool struct {
	BaseTool
	// formulaBlock is the "Công thức áp dụng" text of formulas.yaml.
	formulaBlock string
}

// NewCalculateOvertimePayTool creates the tool; it needs no service.
func NewCalculateOvertimePayTool() *CalculateOvertimePayTool {
	return &CalculateOvertimePayTool{BaseTool: calculateOvertimePayTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculateOvertimePayTool) WithFormulaBlock(block string) *CalculateOvertimePayTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

// labourCalcAnswerNote tells the model what code appends for it (shared by
// the lao-dong-bhxh calculation tools).
const labourCalcAnswerNote = "Hệ thống tự chèn bảng kết quả này, khối Giả định và Công thức áp dụng vào cuối câu trả lời. " +
	"Trong câu trả lời nêu kết luận theo dòng \"Đọc kết quả\" và căn cứ đã tra; không tự tính lại các số.\n"

var overtimeArgs = []string{"tien_luong_gio", "tien_luong_thuc_tra", "so_gio_thuc_te", "so_gio_lam_them", "ty_le_lam_them",
	"so_gio_lam_dem", "ty_le_lam_dem", "so_gio_lam_them_dem", "ty_le_tra_them_lam_them_dem", "ty_le_luong_ban_ngay"}

func (t *CalculateOvertimePayTool) fail(msg string) (*types.ToolResult, error) {
	return &types.ToolResult{Success: false, Error: msg}, fmt.Errorf("%s", msg)
}

// thousandsDotRe is a quoted number with one dot before exactly three
// digits ("50.000"): a thousands separator more likely than a decimal
// point, so it is refused rather than read as 50.
var thousandsDotRe = regexp.MustCompile(`^"\s*\d{1,3}\.\d{3}\s*"$`)

// parseLabourNumbers reads the named numeric arguments that are present;
// invalid lists those that are not plain numbers.
func parseLabourNumbers(raw map[string]json.RawMessage, names []string) (values map[string]float64, invalid []string) {
	values = map[string]float64{}
	for _, name := range names {
		v, present, ok := parseTaxNumber(raw[name])
		switch {
		case !present:
		case !ok || thousandsDotRe.MatchString(strings.TrimSpace(string(raw[name]))):
			invalid = append(invalid, name)
		default:
			values[name] = v
		}
	}
	return values, invalid
}

func optNumber(values map[string]float64, name string) *float64 {
	if v, ok := values[name]; ok {
		return &v
	}
	return nil
}

// Execute checks the figures, then calculates. A missing rate is never
// filled in.
func (t *CalculateOvertimePayTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return t.fail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	var day string
	if b, ok := raw["loai_ngay"]; !ok || json.Unmarshal(b, &day) != nil || strings.TrimSpace(day) == "" {
		return t.fail("Thiếu tham số bắt buộc: loai_ngay (ngay_thuong, ngay_nghi_hang_tuan hoặc ngay_le_tet)")
	}
	values, invalid := parseLabourNumbers(raw, overtimeArgs)
	if len(invalid) > 0 {
		return t.fail("Tham số phải là số (đơn vị đồng cho số tiền, giờ cho số giờ, phần trăm cho tỷ lệ): " + strings.Join(invalid, ", "))
	}
	if (values["so_gio_lam_them"] > 0 || values["so_gio_lam_them_dem"] > 0) && optNumber(values, "ty_le_lam_them") == nil {
		return t.fail("Thiếu tham số: ty_le_lam_them. Không tự giả định: tìm tỷ lệ làm thêm giờ của loại ngày này trong Bộ luật Lao động và nghị định hướng dẫn trong kho tri thức.")
	}
	result, err := laodong.CalculateOvertime(laodong.OvertimeInput{
		DayType:            strings.TrimSpace(day),
		HourlyWage:         values["tien_luong_gio"],
		PeriodPay:          values["tien_luong_thuc_tra"],
		PeriodHours:        values["so_gio_thuc_te"],
		OvertimeHours:      values["so_gio_lam_them"],
		OvertimeRate:       values["ty_le_lam_them"],
		NightHours:         values["so_gio_lam_dem"],
		NightRate:          optNumber(values, "ty_le_lam_dem"),
		NightOvertimeHours: values["so_gio_lam_them_dem"],
		NightOvertimeExtra: optNumber(values, "ty_le_tra_them_lam_them_dem"),
		DaytimeRate:        optNumber(values, "ty_le_luong_ban_ngay"),
	})
	if err != nil {
		return t.fail("Lỗi: " + err.Error())
	}
	block := strings.TrimSpace(result.Render())
	if t.formulaBlock != "" {
		block += "\n\n" + t.formulaBlock
	}
	return &types.ToolResult{Success: true, Output: block + "\n\n" + labourCalcAnswerNote, Data: map[string]interface{}{
		"loai_ngay":               result.In.DayType,
		"tien_luong_gio":          result.HourlyWage,
		"tien_luong_lam_them":     result.OvertimePay,
		"tien_luong_tra_them_dem": result.NightExtra,
		"tien_luong_lam_them_dem": result.NightOvertime,
		"tong_cong":               result.Total,
		"gia_dinh":                result.Assumptions,
		types.ToolDataAnswerBlock: block,
	}}, nil
}
