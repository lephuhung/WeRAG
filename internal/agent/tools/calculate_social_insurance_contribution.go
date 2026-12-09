package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/laodong"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculateSocialInsuranceContribution computes the monthly social,
// health and unemployment insurance contributions of an employee and the
// employer. Fixed-formula tool of the lao-dong-bhxh domain pack:
// selectable per agent, never in the default allowlist.
const ToolCalculateSocialInsuranceContribution = laodong.ToolSocialInsurance

var calculateSocialInsuranceContributionTool = BaseTool{
	name:        ToolCalculateSocialInsuranceContribution,
	description: `Tính số tiền đóng bảo hiểm bắt buộc hằng tháng của người lao động và người sử dụng lao động: tiền lương tính đóng = tiền lương làm căn cứ đóng, không quá mức trần; mỗi khoản = tiền lương tính đóng × tỷ lệ %. Gồm BHXH (bắt buộc), tùy chọn quỹ bảo hiểm tai nạn lao động – bệnh nghề nghiệp, BHYT (cùng mức trần BHXH) và BHTN (mức trần riêng). Trả về bảng kết quả và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Tiền lương lấy từ người dùng; mọi tỷ lệ và mức trần lấy từ Luật Bảo hiểm xã hội, Luật Việc làm, Luật Bảo hiểm y tế và nghị định hướng dẫn tìm được trong kho tri thức (mức trần tính từ mức tham chiếu, lương tối thiểu vùng hiện hành) — thiếu thì hỏi hoặc tìm trước, không tự đoán. Dùng thay cho việc tự nhân chia.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "tien_luong_dong": {
      "type": "number",
      "description": "Tiền lương tháng làm căn cứ đóng (mức lương, phụ cấp lương, khoản bổ sung trả thường xuyên theo hợp đồng), đơn vị đồng"
    },
    "muc_tran_bhxh": {
      "type": "number",
      "description": "Mức tiền lương cao nhất làm căn cứ đóng BHXH (và BHYT) tại tháng đóng, đơn vị đồng, tính theo văn bản hiện hành"
    },
    "ty_le_bhxh_nld": {
      "type": "number",
      "description": "Tỷ lệ đóng BHXH bắt buộc của người lao động, ghi theo PHẦN TRĂM (ví dụ 8 cho 8%)"
    },
    "ty_le_bhxh_nsdld": {
      "type": "number",
      "description": "Tổng tỷ lệ đóng BHXH bắt buộc của người sử dụng lao động vào các quỹ BHXH (không gồm quỹ tai nạn lao động – bệnh nghề nghiệp), ghi theo PHẦN TRĂM"
    },
    "ty_le_tai_nan_lao_dong": {
      "type": "number",
      "description": "Tùy chọn: tỷ lệ đóng quỹ bảo hiểm tai nạn lao động, bệnh nghề nghiệp của người sử dụng lao động, PHẦN TRĂM (ví dụ 0.5 cho 0,5%)"
    },
    "ty_le_bhyt_nld": {
      "type": "number",
      "description": "Tùy chọn (đi cùng ty_le_bhyt_nsdld): tỷ lệ đóng BHYT của người lao động, PHẦN TRĂM"
    },
    "ty_le_bhyt_nsdld": {
      "type": "number",
      "description": "Tùy chọn (đi cùng ty_le_bhyt_nld): tỷ lệ đóng BHYT của người sử dụng lao động, PHẦN TRĂM"
    },
    "ty_le_bhtn_nld": {
      "type": "number",
      "description": "Tùy chọn (đi cùng ty_le_bhtn_nsdld, muc_tran_bhtn): tỷ lệ đóng BHTN của người lao động, PHẦN TRĂM"
    },
    "ty_le_bhtn_nsdld": {
      "type": "number",
      "description": "Tùy chọn: tỷ lệ đóng BHTN của người sử dụng lao động, PHẦN TRĂM"
    },
    "muc_tran_bhtn": {
      "type": "number",
      "description": "Tùy chọn: mức tiền lương cao nhất làm căn cứ đóng BHTN tại tháng đóng (khác mức trần BHXH), đơn vị đồng"
    }
  },
  "required": ["tien_luong_dong", "muc_tran_bhxh", "ty_le_bhxh_nld", "ty_le_bhxh_nsdld"]
}`),
}

// CalculateSocialInsuranceContributionTool wraps laodong.CalculateInsurance.
type CalculateSocialInsuranceContributionTool struct {
	BaseTool
	formulaBlock string
}

// NewCalculateSocialInsuranceContributionTool creates the tool; it needs no
// service.
func NewCalculateSocialInsuranceContributionTool() *CalculateSocialInsuranceContributionTool {
	return &CalculateSocialInsuranceContributionTool{BaseTool: calculateSocialInsuranceContributionTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculateSocialInsuranceContributionTool) WithFormulaBlock(block string) *CalculateSocialInsuranceContributionTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

var (
	insuranceRequired = []string{"tien_luong_dong", "muc_tran_bhxh", "ty_le_bhxh_nld", "ty_le_bhxh_nsdld"}
	insuranceOptional = []string{"ty_le_tai_nan_lao_dong", "ty_le_bhyt_nld", "ty_le_bhyt_nsdld", "ty_le_bhtn_nld", "ty_le_bhtn_nsdld", "muc_tran_bhtn"}
)

func (t *CalculateSocialInsuranceContributionTool) fail(msg string) (*types.ToolResult, error) {
	return &types.ToolResult{Success: false, Error: msg}, fmt.Errorf("%s", msg)
}

// Execute checks the figures, then calculates. A missing rate or cap is
// never filled in.
func (t *CalculateSocialInsuranceContributionTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return t.fail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	values, invalid := parseLabourNumbers(raw, append(append([]string{}, insuranceRequired...), insuranceOptional...))
	if len(invalid) > 0 {
		return t.fail("Tham số phải là số (đơn vị đồng cho số tiền, phần trăm cho tỷ lệ): " + strings.Join(invalid, ", "))
	}
	var missing []string
	for _, name := range insuranceRequired {
		if _, ok := values[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return t.fail("Thiếu tham số bắt buộc: " + strings.Join(missing, ", ") +
			". Không tự giả định: hỏi người dùng tiền lương, tìm tỷ lệ đóng và mức trần trong Luật Bảo hiểm xã hội và văn bản hướng dẫn của kho tri thức.")
	}
	result, err := laodong.CalculateInsurance(laodong.InsuranceInput{
		Wage:                 values["tien_luong_dong"],
		SocialCap:            values["muc_tran_bhxh"],
		SocialEmployee:       values["ty_le_bhxh_nld"],
		SocialEmployer:       values["ty_le_bhxh_nsdld"],
		OccupationalRate:     optNumber(values, "ty_le_tai_nan_lao_dong"),
		HealthEmployee:       optNumber(values, "ty_le_bhyt_nld"),
		HealthEmployer:       optNumber(values, "ty_le_bhyt_nsdld"),
		UnemploymentEmployee: optNumber(values, "ty_le_bhtn_nld"),
		UnemploymentEmployer: optNumber(values, "ty_le_bhtn_nsdld"),
		UnemploymentCap:      optNumber(values, "muc_tran_bhtn"),
	})
	if err != nil {
		return t.fail("Lỗi: " + err.Error())
	}
	block := strings.TrimSpace(result.Render())
	if t.formulaBlock != "" {
		block += "\n\n" + t.formulaBlock
	}
	return &types.ToolResult{Success: true, Output: block + "\n\n" + labourCalcAnswerNote, Data: map[string]interface{}{
		"tien_luong_dong":         result.In.Wage,
		"tien_luong_tinh_dong":    result.SocialBase,
		"bhxh_nld":                result.SocialEmployee,
		"bhxh_nsdld":              result.SocialEmployer,
		"tai_nan_lao_dong_nsdld":  result.Occupational,
		"bhyt_nld":                result.HealthEmployee,
		"bhyt_nsdld":              result.HealthEmployer,
		"bhtn_nld":                result.UnemploymentEmployee,
		"bhtn_nsdld":              result.UnemploymentEmployerPay,
		"tong_nguoi_lao_dong":     result.TotalEmployee,
		"tong_nguoi_su_dung_ld":   result.TotalEmployer,
		"gia_dinh":                result.Assumptions,
		types.ToolDataAnswerBlock: block,
	}}, nil
}
