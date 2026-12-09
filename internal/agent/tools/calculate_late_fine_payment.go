package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/xuphat"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculateLateFinePayment computes the late-payment surcharge on an
// unpaid administrative fine. Fixed-formula tool of the xu-phat-vphc domain
// pack, like calculate_fine_level: selectable per agent, never in the
// default allowlist.
const ToolCalculateLateFinePayment = xuphat.ToolLatePayment

var calculateLateFinePaymentTool = BaseTool{
	name:        ToolCalculateLateFinePayment,
	description: `Tính tiền chậm nộp phạt vi phạm hành chính: tiền chậm nộp = số tiền phạt chưa nộp × tỷ lệ mỗi ngày × số ngày chậm nộp; trả về tiền chậm nộp mỗi ngày, tổng tiền chậm nộp, tổng phải nộp và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Số tiền phạt lấy theo quyết định xử phạt người dùng nêu; tỷ lệ mỗi ngày tra trong Luật Xử lý vi phạm hành chính hiện hành (điều về thủ tục nộp tiền phạt) trong kho tri thức; số ngày chậm nộp do người dùng nêu hoặc đếm từ ngày kế tiếp hết thời hạn thi hành quyết định — thiếu thì tra hoặc hỏi, không tự đoán. Công cụ không đếm ngày.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "so_tien_chua_nop": {
      "type": "number",
      "description": "Số tiền phạt còn chưa nộp theo quyết định xử phạt, đơn vị đồng (ví dụ 5 triệu = 5000000)"
    },
    "ty_le_moi_ngay": {
      "type": "number",
      "description": "Tỷ lệ chậm nộp mỗi ngày theo văn bản đã tra, ghi theo PHẦN TRĂM, lớn hơn 0 và nhỏ hơn 100"
    },
    "so_ngay_cham": {
      "type": "integer",
      "description": "Số ngày chậm nộp (số nguyên ≥ 1), không gồm thời gian xem xét hoãn, giảm, miễn hoặc nộp nhiều lần"
    }
  },
  "required": ["so_tien_chua_nop", "ty_le_moi_ngay", "so_ngay_cham"]
}`),
}

// CalculateLateFinePaymentTool wraps xuphat.CalculateLatePayment.
type CalculateLateFinePaymentTool struct {
	BaseTool
	formulaBlock string
}

// NewCalculateLateFinePaymentTool creates the tool; it needs no service.
func NewCalculateLateFinePaymentTool() *CalculateLateFinePaymentTool {
	return &CalculateLateFinePaymentTool{BaseTool: calculateLateFinePaymentTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculateLateFinePaymentTool) WithFormulaBlock(block string) *CalculateLateFinePaymentTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

var lateFineNumbers = []string{"so_tien_chua_nop", "ty_le_moi_ngay", "so_ngay_cham"}

// Execute checks the arguments, then calculates.
func (t *CalculateLateFinePaymentTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return xuphatFail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	values, missing, invalid := readXuphatNumbers(raw, lateFineNumbers)
	if len(missing) > 0 {
		return xuphatFail("Thiếu tham số bắt buộc: " + strings.Join(missing, ", ") +
			". Không tự giả định: hỏi người dùng số tiền phạt và số ngày chậm, tra tỷ lệ trong Luật Xử lý vi phạm hành chính của kho tri thức.")
	}
	if len(invalid) > 0 {
		return xuphatFail("Tham số phải là số (đơn vị đồng cho số tiền): " + strings.Join(invalid, ", "))
	}
	days, err := xuphat.WholeNumber("so_ngay_cham", values["so_ngay_cham"])
	if err != nil {
		return xuphatFail("Lỗi: " + err.Error())
	}
	result, err := xuphat.CalculateLatePayment(xuphat.LateInput{
		Unpaid: values["so_tien_chua_nop"], DailyRate: values["ty_le_moi_ngay"], Days: days,
	})
	if err != nil {
		return xuphatFail("Lỗi: " + err.Error())
	}
	block := strings.TrimSpace(result.Render())
	if t.formulaBlock != "" {
		block += "\n\n" + t.formulaBlock
	}
	return &types.ToolResult{
		Success: true,
		Output:  block + "\n\n" + xuphatAnswerNote,
		Data: map[string]interface{}{
			"so_tien_chua_nop":        result.In.Unpaid,
			"ty_le_moi_ngay":          result.In.DailyRate,
			"so_ngay_cham":            result.In.Days,
			"tien_cham_nop_moi_ngay":  result.PerDay,
			"tien_cham_nop":           result.Surcharge,
			"tong_phai_nop":           result.Total,
			"gia_dinh":                result.Assumptions,
			types.ToolDataAnswerBlock: block,
		},
	}, nil
}
