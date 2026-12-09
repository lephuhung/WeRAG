package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/laodong"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculateSeveranceAllowance computes a severance (thôi việc) or
// job-loss (mất việc làm) allowance. Fixed-formula tool of the
// lao-dong-bhxh domain pack: selectable per agent, never in the default
// allowlist.
const ToolCalculateSeveranceAllowance = laodong.ToolSeveranceAllowance

var calculateSeveranceAllowanceTool = BaseTool{
	name:        ToolCalculateSeveranceAllowance,
	description: `Tính trợ cấp thôi việc hoặc trợ cấp mất việc làm: thời gian tính trợ cấp = tổng thời gian làm việc thực tế − thời gian đã tham gia bảo hiểm thất nghiệp − thời gian đã được chi trả trợ cấp (đổi ra năm, làm tròn theo nửa năm); trợ cấp = số năm × số tháng lương mỗi năm × tiền lương bình quân; trợ cấp mất việc làm không thấp hơn mức tối thiểu. Trả về bảng kết quả và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Số tháng và tiền lương bình quân lấy từ người dùng; số tháng lương mỗi năm và mức tối thiểu lấy từ Bộ luật Lao động tìm được trong kho tri thức — thiếu thì hỏi hoặc tìm trước, không tự đoán. Công cụ không xét điều kiện được hưởng. Dùng thay cho việc tự nhân chia.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "loai_tro_cap": {
      "type": "string",
      "enum": ["thoi_viec", "mat_viec_lam"],
      "description": "thoi_viec: trợ cấp thôi việc; mat_viec_lam: trợ cấp mất việc làm"
    },
    "tong_thoi_gian_lam_viec_thang": {
      "type": "number",
      "description": "Tổng thời gian đã làm việc thực tế cho người sử dụng lao động này, số tháng nguyên (gồm thử việc, thời gian nghỉ hưởng chế độ theo quy định)"
    },
    "thoi_gian_tham_gia_bhtn_thang": {
      "type": "number",
      "description": "Số tháng đã tham gia bảo hiểm thất nghiệp trong thời gian làm việc cho người sử dụng lao động này (0 nếu không có); hỏi người dùng hoặc xem sổ BHXH, không tự đoán"
    },
    "thoi_gian_da_chi_tra_thang": {
      "type": "number",
      "description": "Số tháng làm việc đã được người sử dụng lao động chi trả trợ cấp thôi việc, mất việc làm trước đây (0 nếu không có)"
    },
    "tien_luong_binh_quan": {
      "type": "number",
      "description": "Tiền lương bình quân theo hợp đồng lao động của các tháng liền kề trước khi nghỉ, đơn vị đồng"
    },
    "muc_huong_moi_nam": {
      "type": "number",
      "description": "Số tháng tiền lương cho mỗi năm làm việc theo loại trợ cấp, tra trong Bộ luật Lao động (ví dụ 0.5 cho nửa tháng lương)"
    },
    "so_thang_luong_toi_thieu": {
      "type": "number",
      "description": "Chỉ cho mat_viec_lam (bắt buộc): mức trợ cấp tối thiểu tính bằng số tháng tiền lương, tra trong Bộ luật Lao động"
    }
  },
  "required": ["loai_tro_cap", "tong_thoi_gian_lam_viec_thang", "thoi_gian_tham_gia_bhtn_thang", "thoi_gian_da_chi_tra_thang", "tien_luong_binh_quan", "muc_huong_moi_nam"]
}`),
}

// CalculateSeveranceAllowanceTool wraps laodong.CalculateSeverance.
type CalculateSeveranceAllowanceTool struct {
	BaseTool
	formulaBlock string
}

// NewCalculateSeveranceAllowanceTool creates the tool; it needs no service.
func NewCalculateSeveranceAllowanceTool() *CalculateSeveranceAllowanceTool {
	return &CalculateSeveranceAllowanceTool{BaseTool: calculateSeveranceAllowanceTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculateSeveranceAllowanceTool) WithFormulaBlock(block string) *CalculateSeveranceAllowanceTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

var (
	severanceRequired = []string{"tong_thoi_gian_lam_viec_thang", "thoi_gian_tham_gia_bhtn_thang", "thoi_gian_da_chi_tra_thang",
		"tien_luong_binh_quan", "muc_huong_moi_nam"}
	severanceOptional = []string{"so_thang_luong_toi_thieu"}
)

func (t *CalculateSeveranceAllowanceTool) fail(msg string) (*types.ToolResult, error) {
	return &types.ToolResult{Success: false, Error: msg}, fmt.Errorf("%s", msg)
}

// Execute checks the figures, then calculates. A missing figure is never
// filled in.
func (t *CalculateSeveranceAllowanceTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return t.fail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	var kind string
	if b, ok := raw["loai_tro_cap"]; !ok || json.Unmarshal(b, &kind) != nil || strings.TrimSpace(kind) == "" {
		return t.fail("Thiếu tham số bắt buộc: loai_tro_cap (thoi_viec hoặc mat_viec_lam)")
	}
	values, invalid := parseLabourNumbers(raw, append(append([]string{}, severanceRequired...), severanceOptional...))
	if len(invalid) > 0 {
		return t.fail("Tham số phải là số (số tháng nguyên, đơn vị đồng cho số tiền): " + strings.Join(invalid, ", "))
	}
	var missing []string
	for _, name := range severanceRequired {
		if _, ok := values[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return t.fail("Thiếu tham số bắt buộc: " + strings.Join(missing, ", ") +
			". Không tự giả định: hỏi người dùng (thời gian làm việc, thời gian đã đóng bảo hiểm thất nghiệp, tiền lương bình quân) hoặc tìm mức hưởng trong Bộ luật Lao động của kho tri thức.")
	}
	result, err := laodong.CalculateSeverance(laodong.SeveranceInput{
		Kind:          strings.TrimSpace(kind),
		TotalMonths:   values["tong_thoi_gian_lam_viec_thang"],
		InsuredMonths: values["thoi_gian_tham_gia_bhtn_thang"],
		PaidMonths:    values["thoi_gian_da_chi_tra_thang"],
		AverageWage:   values["tien_luong_binh_quan"],
		MonthsPerYear: values["muc_huong_moi_nam"],
		MinimumMonths: optNumber(values, "so_thang_luong_toi_thieu"),
	})
	if err != nil {
		return t.fail("Lỗi: " + err.Error())
	}
	block := strings.TrimSpace(result.Render())
	if t.formulaBlock != "" {
		block += "\n\n" + t.formulaBlock
	}
	return &types.ToolResult{Success: true, Output: block + "\n\n" + labourCalcAnswerNote, Data: map[string]interface{}{
		"loai_tro_cap":            result.In.Kind,
		"so_thang_tinh_tro_cap":   result.Months,
		"so_nam_tinh_tro_cap":     result.Years,
		"tien_luong_binh_quan":    result.In.AverageWage,
		"tro_cap":                 result.Amount,
		"ap_dung_muc_toi_thieu":   result.FloorApplied,
		"gia_dinh":                result.Assumptions,
		types.ToolDataAnswerBlock: block,
	}}, nil
}
