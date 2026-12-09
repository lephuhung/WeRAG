package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/datdai"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculatePropertyTransferCosts computes lệ phí trước bạ and thuế TNCN
// of a house or land transfer. Fixed-formula tool of the dat-dai-nha-o
// domain pack (docs/domain-pack-standard.md §4.1): selectable per agent,
// never in the default allowlist.
const ToolCalculatePropertyTransferCosts = datdai.ToolTransferCosts

var calculatePropertyTransferCostsTool = BaseTool{
	name:        ToolCalculatePropertyTransferCosts,
	description: `Tính lệ phí trước bạ và thuế thu nhập cá nhân khi chuyển nhượng, mua bán nhà, đất: giá tính = giá trên hợp đồng, nếu thấp hơn giá trị theo giá nhà nước (diện tích đất × đơn giá bảng giá đất + giá trị nhà theo giá Ủy ban nhân dân cấp tỉnh) thì lấy giá nhà nước; lệ phí trước bạ = giá tính × tỷ lệ %; thuế TNCN = giá tính × thuế suất %. Trả về bảng kết quả, tổng và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Giá hợp đồng, diện tích lấy từ người dùng; đơn giá bảng giá đất của tỉnh, giá trị nhà, tỷ lệ lệ phí trước bạ, thuế suất TNCN lấy từ văn bản hiện hành tìm được trong kho tri thức — thiếu thì hỏi hoặc tìm trước, không tự đoán. Không xét miễn thuế, miễn lệ phí (kiểm tra riêng); không dùng cho thừa kế, tặng cho.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "gia_hop_dong": {
      "type": "number",
      "description": "Tổng giá ghi trên hợp đồng chuyển nhượng, đơn vị đồng (ví dụ 2 tỷ = 2000000000)"
    },
    "dien_tich_dat": {
      "type": "number",
      "description": "Diện tích đất chuyển nhượng, m²"
    },
    "don_gia_dat_bang_gia": {
      "type": "number",
      "description": "Giá 1 m² đất của thửa trong bảng giá đất của tỉnh (nhân hệ số điều chỉnh giá đất nếu có) tại thời điểm kê khai, đồng/m²"
    },
    "gia_tri_nha_theo_ubnd": {
      "type": "number",
      "description": "Giá trị nhà theo giá tính lệ phí trước bạ nhà của Ủy ban nhân dân cấp tỉnh (diện tích sàn × giá 1 m² × tỷ lệ chất lượng còn lại), đồng; 0 nếu chỉ chuyển nhượng đất"
    },
    "ty_le_le_phi_truoc_ba": {
      "type": "number",
      "description": "Tỷ lệ lệ phí trước bạ đối với nhà, đất theo văn bản hiện hành, ghi theo PHẦN TRĂM (0.5 nghĩa là 0,5%)"
    },
    "thue_suat_tncn": {
      "type": "number",
      "description": "Thuế suất thuế TNCN đối với thu nhập từ chuyển nhượng bất động sản theo văn bản hiện hành, ghi theo PHẦN TRĂM (2 nghĩa là 2%)"
    },
    "gia_dat_hop_dong": {
      "type": "number",
      "description": "Tùy chọn, chỉ khi hợp đồng ghi riêng: giá đất trên hợp đồng, đồng (cần kèm gia_nha_hop_dong; tổng hai phần bằng gia_hop_dong)"
    },
    "gia_nha_hop_dong": {
      "type": "number",
      "description": "Tùy chọn, chỉ khi hợp đồng ghi riêng: giá nhà trên hợp đồng, đồng (cần kèm gia_dat_hop_dong)"
    }
  },
  "required": ["gia_hop_dong", "dien_tich_dat", "don_gia_dat_bang_gia", "gia_tri_nha_theo_ubnd", "ty_le_le_phi_truoc_ba", "thue_suat_tncn"]
}`),
}

// CalculatePropertyTransferCostsTool wraps datdai.CalculateTransferCosts.
type CalculatePropertyTransferCostsTool struct {
	BaseTool
	// formulaBlock is the "Công thức áp dụng" text of formulas.yaml.
	formulaBlock string
}

// NewCalculatePropertyTransferCostsTool creates the tool; it needs no service.
func NewCalculatePropertyTransferCostsTool() *CalculatePropertyTransferCostsTool {
	return &CalculatePropertyTransferCostsTool{BaseTool: calculatePropertyTransferCostsTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculatePropertyTransferCostsTool) WithFormulaBlock(block string) *CalculatePropertyTransferCostsTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

const propertyTransferAnswerNote = "Hệ thống tự chèn bảng kết quả này, khối Giả định và Công thức áp dụng vào cuối câu trả lời. " +
	"Trong câu trả lời nêu kết luận theo dòng \"Đọc kết quả\", căn cứ đã tra và các trường hợp miễn cần kiểm tra; không tự tính lại các số.\n"

var (
	propertyTransferRequired = []string{"gia_hop_dong", "dien_tich_dat", "don_gia_dat_bang_gia", "gia_tri_nha_theo_ubnd",
		"ty_le_le_phi_truoc_ba", "thue_suat_tncn"}
	propertyTransferOptional = []string{"gia_dat_hop_dong", "gia_nha_hop_dong"}
)

func (t *CalculatePropertyTransferCostsTool) fail(msg string) (*types.ToolResult, error) {
	return &types.ToolResult{Success: false, Error: msg}, fmt.Errorf("%s", msg)
}

// Execute checks the figures, then calculates. A missing figure is never
// filled in.
func (t *CalculatePropertyTransferCostsTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	values, missing, invalid, err := landCalcArgs(args, propertyTransferRequired, propertyTransferOptional)
	if err != nil {
		return t.fail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	if len(missing) > 0 {
		return t.fail("Thiếu tham số bắt buộc: " + strings.Join(missing, ", ") +
			". Không tự giả định: hỏi người dùng (giá hợp đồng, diện tích, tỉnh/thành) hoặc tìm bảng giá đất, tỷ lệ lệ phí trước bạ, thuế suất TNCN trong kho tri thức.")
	}
	if len(invalid) > 0 {
		return t.fail("Tham số phải là số (đơn vị đồng cho số tiền, m² cho diện tích): " + strings.Join(invalid, ", "))
	}
	result, err := datdai.CalculateTransferCosts(datdai.TransferInput{
		ContractPrice: values["gia_hop_dong"],
		LandArea:      values["dien_tich_dat"],
		LandUnitPrice: values["don_gia_dat_bang_gia"],
		HouseValue:    values["gia_tri_nha_theo_ubnd"],
		ContractLand:  landOptValue(values, "gia_dat_hop_dong"),
		ContractHouse: landOptValue(values, "gia_nha_hop_dong"),
		FeeRatio:      values["ty_le_le_phi_truoc_ba"],
		PITRate:       values["thue_suat_tncn"],
	})
	if err != nil {
		return t.fail("Lỗi: " + err.Error())
	}
	block := strings.TrimSpace(result.Render())
	if t.formulaBlock != "" {
		block += "\n\n" + t.formulaBlock
	}
	data := map[string]interface{}{
		"gia_hop_dong":              result.In.ContractPrice,
		"gia_tri_theo_gia_nha_nuoc": result.StateValue,
		"gia_tinh":                  result.Base,
		"tinh_theo_gia_hop_dong":    result.ContractUse,
		"le_phi_truoc_ba":           result.Fee,
		"thue_tncn":                 result.PIT,
		"tong_chi_phi":              result.Total,
		"gia_dinh":                  result.Assumptions,
		types.ToolDataAnswerBlock:   block,
	}
	return &types.ToolResult{Success: true, Output: block + "\n\n" + propertyTransferAnswerNote, Data: data}, nil
}

// landCalcArgs reads the numeric arguments of a calculation tool: required
// ones missing are listed, present ones that are not plain numbers are
// invalid (parseTaxNumber).
func landCalcArgs(args json.RawMessage, required, optional []string) (values map[string]float64, missing, invalid []string, err error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return nil, nil, nil, err
	}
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
	return values, missing, invalid, nil
}

func landOptValue(values map[string]float64, name string) *float64 {
	if v, ok := values[name]; ok {
		return &v
	}
	return nil
}
