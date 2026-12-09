package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/hopdong"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculateContractPenalty computes a contract penalty (phạt vi phạm)
// and checks the agreed rate against a statutory cap. Fixed-formula tool of
// the hop-dong-dan-su-thuong-mai domain pack: selectable per agent, never in
// the default allowlist.
const ToolCalculateContractPenalty = hopdong.ToolContractPenalty

var calculateContractPenaltyTool = BaseTool{
	name:        ToolCalculateContractPenalty,
	description: `Tính tiền phạt vi phạm hợp đồng: tiền phạt = giá trị phần nghĩa vụ bị vi phạm × tỷ lệ phạt thỏa thuận (%); nếu phạt theo ngày thì tỷ lệ tổng = tỷ lệ mỗi ngày × số ngày vi phạm. So với mức trần của luật áp dụng (nếu có): cho biết tỷ lệ thỏa thuận có vượt trần không và tiền phạt ở mức trần. Trả về bảng kết quả và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Giá trị phần vi phạm, tỷ lệ phạt, số ngày lấy từ người dùng/hợp đồng; mức trần lấy từ văn bản tìm được trong kho tri thức — thiếu thì hỏi hoặc tìm trước, không tự đoán. Phải chọn rõ: có muc_tran (kèm can_cu_tran) hoặc khong_ap_dung_tran = true. Dùng thay cho việc tự nhân chia.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "gia_tri_vi_pham": {
      "type": "number",
      "description": "Giá trị phần nghĩa vụ hợp đồng bị vi phạm, đơn vị đồng, lớn hơn 0 (ví dụ 500 triệu = 500000000); không phải tổng giá trị hợp đồng trừ khi cả hợp đồng bị vi phạm"
    },
    "ty_le_phat": {
      "type": "number",
      "description": "Tỷ lệ phạt các bên thỏa thuận, ghi theo PHẦN TRĂM (12 cho 12%; 0.1 cho 0,1%); nếu hợp đồng phạt theo ngày thì là tỷ lệ mỗi ngày và cần so_ngay_vi_pham"
    },
    "so_ngay_vi_pham": {
      "type": "number",
      "description": "Tùy chọn: số ngày vi phạm (số nguyên) khi hợp đồng quy định tỷ lệ phạt cho mỗi ngày"
    },
    "muc_tran": {
      "type": "number",
      "description": "Mức trần tổng mức phạt theo luật áp dụng, ghi theo PHẦN TRĂM giá trị phần nghĩa vụ bị vi phạm, tra trong văn bản của kho tri thức; cần kèm can_cu_tran. Không dùng cùng khong_ap_dung_tran"
    },
    "can_cu_tran": {
      "type": "string",
      "description": "Bắt buộc khi có muc_tran: số hiệu văn bản và điều quy định mức trần, đã tra trong lượt này (ví dụ: Điều 301 Luật Thương mại 36/2005/QH11)"
    },
    "khong_ap_dung_tran": {
      "type": "boolean",
      "description": "Chỉ đặt true khi đã tra luật áp dụng cho hợp đồng này và luật đó KHÔNG giới hạn mức phạt; thay cho muc_tran, không dùng cùng lúc"
    }
  },
  "required": ["gia_tri_vi_pham", "ty_le_phat"]
}`),
}

// CalculateContractPenaltyTool wraps hopdong.CalculatePenalty for the agent.
type CalculateContractPenaltyTool struct {
	BaseTool
	// formulaBlock is the "Công thức áp dụng" text of formulas.yaml.
	formulaBlock string
}

// NewCalculateContractPenaltyTool creates the tool; it needs no service.
func NewCalculateContractPenaltyTool() *CalculateContractPenaltyTool {
	return &CalculateContractPenaltyTool{BaseTool: calculateContractPenaltyTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculateContractPenaltyTool) WithFormulaBlock(block string) *CalculateContractPenaltyTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

const contractCalcAnswerNote = "Hệ thống tự chèn bảng kết quả này, khối Giả định và Công thức áp dụng vào cuối câu trả lời. " +
	"Trong câu trả lời nêu kết luận theo dòng \"Đọc kết quả\" và căn cứ đã tra; không tự tính lại các số.\n"

func (t *CalculateContractPenaltyTool) fail(msg string) (*types.ToolResult, error) {
	return &types.ToolResult{Success: false, Error: msg}, fmt.Errorf("%s", msg)
}

// Execute checks the figures, then calculates. A missing figure is never
// filled in, and the cap is never assumed either way.
func (t *CalculateContractPenaltyTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return t.fail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	values, missing, invalid := parseCalcNumbers(raw, []string{"gia_tri_vi_pham", "ty_le_phat"}, []string{"so_ngay_vi_pham", "muc_tran"})
	if len(missing) > 0 {
		return t.fail("Thiếu tham số bắt buộc: " + strings.Join(missing, ", ") +
			". Không tự giả định: hỏi người dùng giá trị phần nghĩa vụ bị vi phạm và tỷ lệ phạt trong hợp đồng.")
	}
	if len(invalid) > 0 {
		return t.fail("Tham số phải là số (đơn vị đồng cho số tiền, phần trăm cho tỷ lệ): " + strings.Join(invalid, ", "))
	}
	noCap, err := optionalBool(raw, "khong_ap_dung_tran")
	if err != nil {
		return t.fail(err.Error())
	}
	basis, err := optionalString(raw, "can_cu_tran")
	if err != nil {
		return t.fail(err.Error())
	}
	result, err := hopdong.CalculatePenalty(hopdong.PenaltyInput{
		Value:    values["gia_tri_vi_pham"],
		Rate:     values["ty_le_phat"],
		Days:     optionalNumber(values, "so_ngay_vi_pham"),
		Cap:      optionalNumber(values, "muc_tran"),
		CapBasis: basis,
		NoCap:    noCap,
	})
	if err != nil {
		return t.fail("Lỗi: " + err.Error())
	}
	block := strings.TrimSpace(result.Render())
	if t.formulaBlock != "" {
		block += "\n\n" + t.formulaBlock
	}
	data := map[string]interface{}{
		"gia_tri_vi_pham":         result.In.Value,
		"ty_le_phat":              result.In.Rate,
		"ty_le_phat_tong":         result.TotalRate,
		"tien_phat_thoa_thuan":    result.Agreed,
		"ap_dung_tran":            result.HasCap,
		"tien_phat_ap_dung":       result.Applicable,
		"gia_dinh":                result.Assumptions,
		types.ToolDataAnswerBlock: block,
	}
	if result.HasCap {
		data["muc_tran"] = *result.In.Cap
		data["can_cu_tran"] = result.In.CapBasis
		data["vuot_tran"] = result.OverCap
		data["tien_phat_theo_tran"] = result.AtCap
	}
	return &types.ToolResult{Success: true, Output: block + "\n\n" + contractCalcAnswerNote, Data: data}, nil
}

// parseCalcNumbers reads the required and optional numeric arguments with
// parseTaxNumber: names absent from required are only read when present.
func parseCalcNumbers(raw map[string]json.RawMessage, required, optional []string) (values map[string]float64, missing, invalid []string) {
	values = map[string]float64{}
	for _, name := range append(append([]string{}, required...), optional...) {
		value, present, ok := parseTaxNumber(raw[name])
		switch {
		case !present:
			if contains(required, name) {
				missing = append(missing, name)
			}
		case !ok:
			invalid = append(invalid, name)
		default:
			values[name] = value
		}
	}
	return values, missing, invalid
}

func optionalNumber(values map[string]float64, name string) *float64 {
	if v, ok := values[name]; ok {
		return &v
	}
	return nil
}

func optionalBool(raw map[string]json.RawMessage, name string) (bool, error) {
	b, ok := raw[name]
	if !ok || strings.TrimSpace(string(b)) == "null" {
		return false, nil
	}
	var v bool
	if err := json.Unmarshal(b, &v); err != nil {
		return false, fmt.Errorf("%s phải là true hoặc false", name)
	}
	return v, nil
}

func optionalString(raw map[string]json.RawMessage, name string) (string, error) {
	b, ok := raw[name]
	if !ok || strings.TrimSpace(string(b)) == "null" {
		return "", nil
	}
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return "", fmt.Errorf("%s phải là chuỗi (số hiệu văn bản và điều)", name)
	}
	return strings.TrimSpace(v), nil
}
