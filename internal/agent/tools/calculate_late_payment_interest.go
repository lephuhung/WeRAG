package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/hopdong"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculateLatePaymentInterest computes simple interest on a late
// payment (lãi chậm trả) and the part above an interest-rate limit.
// Fixed-formula tool of the hop-dong-dan-su-thuong-mai domain pack:
// selectable per agent, never in the default allowlist.
const ToolCalculateLatePaymentInterest = hopdong.ToolLatePaymentInterest

var calculateLatePaymentInterestTool = BaseTool{
	name:        ToolCalculateLatePaymentInterest,
	description: `Tính lãi chậm trả (lãi đơn): tiền lãi = số tiền chậm trả × lãi suất năm (%) × số ngày chậm trả ÷ số ngày cơ sở của năm. Tùy chọn so với lãi suất giới hạn của luật (tra trong kho tri thức): cho biết lãi suất có vượt không, tiền lãi ở mức giới hạn và phần vượt. Không tính lãi nhập gốc. Trả về bảng kết quả và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Số tiền, số ngày, lãi suất thỏa thuận và số ngày cơ sở của năm (360/365/366 theo hợp đồng) lấy từ người dùng; lãi suất giới hạn lấy từ văn bản tìm được — thiếu thì hỏi hoặc tìm trước, không tự đoán. Dùng thay cho việc tự nhân chia.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "so_tien_cham_tra": {
      "type": "number",
      "description": "Số tiền chậm trả, đơn vị đồng, lớn hơn 0 (ví dụ 200 triệu = 200000000)"
    },
    "lai_suat_nam": {
      "type": "number",
      "description": "Lãi suất áp dụng cho số tiền chậm trả, PHẦN TRĂM MỖI NĂM (10 cho 10%/năm); hợp đồng ghi theo ngày/tháng thì quy đổi ra năm theo cách hợp đồng quy định"
    },
    "so_ngay_cham_tra": {
      "type": "number",
      "description": "Số ngày chậm trả, số nguyên từ 1"
    },
    "so_ngay_co_so_nam": {
      "type": "number",
      "description": "Số ngày của năm dùng để chia lãi suất năm: 360, 365 hoặc 366, theo thỏa thuận trong hợp đồng; không có thì hỏi người dùng"
    },
    "lai_suat_gioi_han": {
      "type": "number",
      "description": "Tùy chọn: lãi suất giới hạn theo luật, PHẦN TRĂM MỖI NĂM, tra trong văn bản của kho tri thức; cần kèm can_cu_gioi_han"
    },
    "can_cu_gioi_han": {
      "type": "string",
      "description": "Bắt buộc khi có lai_suat_gioi_han: số hiệu văn bản và điều quy định lãi suất giới hạn, đã tra trong lượt này"
    }
  },
  "required": ["so_tien_cham_tra", "lai_suat_nam", "so_ngay_cham_tra", "so_ngay_co_so_nam"]
}`),
}

// CalculateLatePaymentInterestTool wraps hopdong.CalculateLateInterest.
type CalculateLatePaymentInterestTool struct {
	BaseTool
	// formulaBlock is the "Công thức áp dụng" text of formulas.yaml.
	formulaBlock string
}

// NewCalculateLatePaymentInterestTool creates the tool; it needs no service.
func NewCalculateLatePaymentInterestTool() *CalculateLatePaymentInterestTool {
	return &CalculateLatePaymentInterestTool{BaseTool: calculateLatePaymentInterestTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculateLatePaymentInterestTool) WithFormulaBlock(block string) *CalculateLatePaymentInterestTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

func (t *CalculateLatePaymentInterestTool) fail(msg string) (*types.ToolResult, error) {
	return &types.ToolResult{Success: false, Error: msg}, fmt.Errorf("%s", msg)
}

// Execute checks the figures, then calculates. A missing figure is never
// filled in.
func (t *CalculateLatePaymentInterestTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return t.fail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	values, missing, invalid := parseCalcNumbers(raw,
		[]string{"so_tien_cham_tra", "lai_suat_nam", "so_ngay_cham_tra", "so_ngay_co_so_nam"}, []string{"lai_suat_gioi_han"})
	if len(missing) > 0 {
		return t.fail("Thiếu tham số bắt buộc: " + strings.Join(missing, ", ") +
			". Không tự giả định: hỏi người dùng số tiền, số ngày chậm trả, lãi suất và số ngày cơ sở của năm trong hợp đồng.")
	}
	if len(invalid) > 0 {
		return t.fail("Tham số phải là số (đơn vị đồng cho số tiền, phần trăm mỗi năm cho lãi suất): " + strings.Join(invalid, ", "))
	}
	basis, err := optionalString(raw, "can_cu_gioi_han")
	if err != nil {
		return t.fail(err.Error())
	}
	result, err := hopdong.CalculateLateInterest(hopdong.InterestInput{
		Amount:     values["so_tien_cham_tra"],
		Rate:       values["lai_suat_nam"],
		Days:       values["so_ngay_cham_tra"],
		DayBasis:   values["so_ngay_co_so_nam"],
		Limit:      optionalNumber(values, "lai_suat_gioi_han"),
		LimitBasis: basis,
	})
	if err != nil {
		return t.fail("Lỗi: " + err.Error())
	}
	block := strings.TrimSpace(result.Render())
	if t.formulaBlock != "" {
		block += "\n\n" + t.formulaBlock
	}
	data := map[string]interface{}{
		"so_tien_cham_tra":        result.In.Amount,
		"lai_suat_nam":            result.In.Rate,
		"so_ngay_cham_tra":        result.In.Days,
		"so_ngay_co_so_nam":       result.In.DayBasis,
		"tien_lai":                result.Interest,
		"tien_lai_ap_dung":        result.Applicable,
		"gia_dinh":                result.Assumptions,
		types.ToolDataAnswerBlock: block,
	}
	if result.HasLimit {
		data["lai_suat_gioi_han"] = *result.In.Limit
		data["can_cu_gioi_han"] = result.In.LimitBasis
		data["vuot_gioi_han"] = result.OverLimit
		data["tien_lai_theo_gioi_han"] = result.AtLimit
		data["phan_vuot"] = result.Excess
	}
	return &types.ToolResult{Success: true, Output: block + "\n\n" + contractCalcAnswerNote, Data: data}, nil
}
