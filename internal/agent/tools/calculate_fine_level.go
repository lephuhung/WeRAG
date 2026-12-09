package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/xuphat"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculateFineLevel computes the fine within a statutory frame from
// the counted mitigating and aggravating circumstances. Fixed-formula tool
// of the xu-phat-vphc domain pack (docs/domain-pack-standard.md §4.1):
// selectable per agent, never in the default allowlist.
const ToolCalculateFineLevel = xuphat.ToolFineLevel

var calculateFineLevelTool = BaseTool{
	name:        ToolCalculateFineLevel,
	description: `Tính mức phạt tiền của MỘT hành vi vi phạm hành chính trong khung tiền phạt: mức trung bình của khung; còn 01 tình tiết giảm nhẹ (sau khi mỗi tình tiết giảm nhẹ giảm trừ một tình tiết tăng nặng) thì khoảng từ trên mức tối thiểu đến dưới mức trung bình; còn 01 tình tiết tăng nặng thì từ trên mức trung bình đến dưới mức tối đa; từ 02 tình tiết trở lên thì mức tối thiểu / tối đa. Trả về bảng kết quả, những gì người có thẩm quyền còn phải xác định và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Khung tiền phạt lấy từ điểm, khoản, điều của nghị định xử phạt hiện hành đã tra trong kho tri thức; hệ số đối tượng lấy từ điều quy định mức phạt đối với cá nhân, tổ chức của nghị định đó — thiếu thì tra hoặc hỏi, không tự đoán. Dùng thay cho việc tự cộng, chia.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "muc_toi_thieu": {
      "type": "number",
      "description": "Mức tối thiểu của khung tiền phạt ĐÚNG NHƯ NGHỊ ĐỊNH GHI, đơn vị đồng (ví dụ 4 triệu = 4000000)"
    },
    "muc_toi_da": {
      "type": "number",
      "description": "Mức tối đa của khung tiền phạt đúng như nghị định ghi, đơn vị đồng, lớn hơn mức tối thiểu"
    },
    "doi_tuong": {
      "type": "string",
      "enum": ["ca_nhan", "to_chuc"],
      "description": "Đối tượng bị phạt: ca_nhan hoặc to_chuc (hộ kinh doanh, hộ gia đình: theo cách nghị định quy định, thường như cá nhân)"
    },
    "he_so_doi_tuong": {
      "type": "number",
      "description": "Hệ số đổi khung nghị định ghi sang khung của đối tượng bị phạt, tra trong điều quy định mức phạt đối với cá nhân, tổ chức của nghị định (và Luật Xử lý vi phạm hành chính): 1 khi nghị định ghi khung cho đúng đối tượng này; ví dụ nghị định ghi khung cho cá nhân mà phạt tổ chức thì nhập hệ số nghị định quy định cho tổ chức; nghị định ghi khung cho tổ chức mà phạt cá nhân thì nhập phân số tương ứng"
    },
    "so_tinh_tiet_giam_nhe": {
      "type": "integer",
      "description": "Số tình tiết giảm nhẹ đã xác định theo Luật Xử lý vi phạm hành chính và nghị định; 0 nếu không có"
    },
    "so_tinh_tiet_tang_nang": {
      "type": "integer",
      "description": "Số tình tiết tăng nặng đã xác định; 0 nếu không có; tình tiết đã là hành vi vi phạm thì không tính"
    }
  },
  "required": ["muc_toi_thieu", "muc_toi_da", "doi_tuong", "he_so_doi_tuong", "so_tinh_tiet_giam_nhe", "so_tinh_tiet_tang_nang"]
}`),
}

// CalculateFineLevelTool wraps xuphat.CalculateFineLevel for the agent.
type CalculateFineLevelTool struct {
	BaseTool
	// formulaBlock is the "Công thức áp dụng" text of formulas.yaml.
	formulaBlock string
}

// NewCalculateFineLevelTool creates the tool; it needs no service.
func NewCalculateFineLevelTool() *CalculateFineLevelTool {
	return &CalculateFineLevelTool{BaseTool: calculateFineLevelTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculateFineLevelTool) WithFormulaBlock(block string) *CalculateFineLevelTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

// xuphatAnswerNote tells the model what code appends for it.
const xuphatAnswerNote = "Hệ thống tự chèn bảng kết quả này, khối Giả định và Công thức áp dụng vào cuối câu trả lời. " +
	"Trong câu trả lời nêu kết luận theo dòng \"Đọc kết quả\" và căn cứ (điểm, khoản, điều, số hiệu) đã tra; không tự tính lại các số.\n"

var fineLevelNumbers = []string{"muc_toi_thieu", "muc_toi_da", "he_so_doi_tuong", "so_tinh_tiet_giam_nhe", "so_tinh_tiet_tang_nang"}

func xuphatFail(msg string) (*types.ToolResult, error) {
	return &types.ToolResult{Success: false, Error: msg}, fmt.Errorf("%s", msg)
}

// readXuphatNumbers reads the named numeric arguments; missing and
// non-numeric ones are listed, never filled in.
func readXuphatNumbers(raw map[string]json.RawMessage, names []string) (map[string]float64, []string, []string) {
	values := map[string]float64{}
	var missing, invalid []string
	for _, name := range names {
		value, present, ok := parseTaxNumber(raw[name])
		switch {
		case !present:
			missing = append(missing, name)
		case !ok:
			invalid = append(invalid, name)
		default:
			values[name] = value
		}
	}
	return values, missing, invalid
}

// Execute checks the arguments, then calculates.
func (t *CalculateFineLevelTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return xuphatFail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	values, missing, invalid := readXuphatNumbers(raw, fineLevelNumbers)
	var subject string
	if b, ok := raw["doi_tuong"]; !ok || json.Unmarshal(b, &subject) != nil || strings.TrimSpace(subject) == "" {
		missing = append(missing, "doi_tuong")
	}
	if len(missing) > 0 {
		return xuphatFail("Thiếu tham số bắt buộc: " + strings.Join(missing, ", ") +
			". Không tự giả định: tra khung tiền phạt và hệ số đối tượng trong nghị định xử phạt của kho tri thức, hỏi người dùng về tình tiết.")
	}
	if len(invalid) > 0 {
		return xuphatFail("Tham số phải là số (đơn vị đồng cho số tiền): " + strings.Join(invalid, ", "))
	}
	mit, err := xuphat.WholeNumber("so_tinh_tiet_giam_nhe", values["so_tinh_tiet_giam_nhe"])
	if err != nil {
		return xuphatFail("Lỗi: " + err.Error())
	}
	agg, err := xuphat.WholeNumber("so_tinh_tiet_tang_nang", values["so_tinh_tiet_tang_nang"])
	if err != nil {
		return xuphatFail("Lỗi: " + err.Error())
	}
	result, err := xuphat.CalculateFineLevel(xuphat.FineInput{
		Min: values["muc_toi_thieu"], Max: values["muc_toi_da"], SubjectFactor: values["he_so_doi_tuong"],
		Mitigating: mit, Aggravating: agg, Subject: strings.TrimSpace(subject),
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
			"doi_tuong":               result.In.Subject,
			"muc_toi_thieu":           result.In.Min,
			"muc_toi_da":              result.In.Max,
			"he_so_doi_tuong":         result.In.SubjectFactor,
			"khung_toi_thieu":         result.FrameMin,
			"khung_toi_da":            result.FrameMax,
			"muc_trung_binh":          result.Average,
			"tinh_tiet_rong":          result.Net,
			"muc_duoi":                result.Lower,
			"muc_tren":                result.Upper,
			"co_dinh":                 result.Fixed,
			"can_xac_dinh":            result.ToDecide,
			"gia_dinh":                result.Assumptions,
			types.ToolDataAnswerBlock: block,
		},
	}, nil
}
