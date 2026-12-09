package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/domaintools/datdai"
	"github.com/Tencent/WeKnora/internal/types"
)

// ToolCalculateLandUseFeeOnConversion computes tiền sử dụng đất when a
// household converts land to residential land. Fixed-formula tool of the
// dat-dai-nha-o domain pack: selectable per agent, never in the default
// allowlist.
const ToolCalculateLandUseFeeOnConversion = datdai.ToolConversionFee

var calculateLandUseFeeOnConversionTool = BaseTool{
	name:        ToolCalculateLandUseFeeOnConversion,
	description: `Tính tiền sử dụng đất khi hộ gia đình, cá nhân chuyển mục đích sang đất ở, cho hai trường hợp: (1) đất nông nghiệp được Nhà nước giao không thu tiền sử dụng đất (hoặc nhận chuyển nhượng hợp pháp loại đất này): tiền sử dụng đất = diện tích × (giá đất ở − giá đất nông nghiệp), không âm; (2) đất vườn, ao, đất nông nghiệp trong cùng thửa có đất ở: chênh lệch tính theo ba bậc của hạn mức giao đất ở với tỷ lệ % của từng bậc. Trả về bảng kết quả và khối "Giả định" (hệ thống tự chèn vào câu trả lời). Diện tích lấy từ người dùng; giá đất (bảng giá đất × hệ số điều chỉnh nếu có), hạn mức giao đất ở của tỉnh và tỷ lệ các bậc lấy từ văn bản hiện hành tìm được trong kho tri thức — thiếu thì hỏi tỉnh/thành hoặc tìm trước, không tự đoán. Nguồn gốc đất khác (đất thuê, đất phi nông nghiệp) không tính được; không tính miễn, giảm.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "truong_hop": {
      "type": "string",
      "enum": ["dat_nong_nghiep_duoc_giao_khong_thu_tien", "vuon_ao_cung_thua_co_dat_o"],
      "description": "Nguồn gốc đất: dat_nong_nghiep_duoc_giao_khong_thu_tien (tính toàn bộ chênh lệch) hoặc vuon_ao_cung_thua_co_dat_o (tính theo bậc hạn mức, chỉ một lần cho một hộ, một thửa)"
    },
    "dien_tich": {
      "type": "number",
      "description": "Diện tích chuyển mục đích sang đất ở, m²"
    },
    "gia_dat_sau": {
      "type": "number",
      "description": "Giá 1 m² đất ở của thửa theo bảng giá đất của tỉnh (nhân hệ số điều chỉnh giá đất nếu có), đồng/m²"
    },
    "gia_dat_truoc": {
      "type": "number",
      "description": "Giá 1 m² đất nông nghiệp tương ứng theo bảng giá đất của tỉnh (nhân hệ số điều chỉnh nếu có), đồng/m²"
    },
    "han_muc_giao_dat_o": {
      "type": "number",
      "description": "Chỉ trường hợp vuon_ao_cung_thua_co_dat_o: hạn mức giao đất ở của tỉnh áp dụng cho thửa đất, m²"
    },
    "ty_le_trong_han_muc": {
      "type": "number",
      "description": "Chỉ trường hợp vuon_ao_cung_thua_co_dat_o: tỷ lệ % chênh lệch thu cho diện tích trong hạn mức, ghi theo PHẦN TRĂM"
    },
    "ty_le_vuot_khong_qua_mot_lan": {
      "type": "number",
      "description": "Chỉ trường hợp vuon_ao_cung_thua_co_dat_o: tỷ lệ % chênh lệch cho diện tích vượt hạn mức nhưng không quá một lần hạn mức, ghi theo PHẦN TRĂM"
    },
    "ty_le_vuot_qua_mot_lan": {
      "type": "number",
      "description": "Chỉ trường hợp vuon_ao_cung_thua_co_dat_o: tỷ lệ % chênh lệch cho diện tích vượt quá một lần hạn mức, ghi theo PHẦN TRĂM"
    }
  },
  "required": ["truong_hop", "dien_tich", "gia_dat_sau", "gia_dat_truoc"]
}`),
}

// CalculateLandUseFeeOnConversionTool wraps datdai.CalculateConversionFee.
type CalculateLandUseFeeOnConversionTool struct {
	BaseTool
	// formulaBlock is the "Công thức áp dụng" text of formulas.yaml.
	formulaBlock string
}

// NewCalculateLandUseFeeOnConversionTool creates the tool; it needs no service.
func NewCalculateLandUseFeeOnConversionTool() *CalculateLandUseFeeOnConversionTool {
	return &CalculateLandUseFeeOnConversionTool{BaseTool: calculateLandUseFeeOnConversionTool}
}

// WithFormulaBlock sets the formulas text appended to every result.
func (t *CalculateLandUseFeeOnConversionTool) WithFormulaBlock(block string) *CalculateLandUseFeeOnConversionTool {
	t.formulaBlock = strings.TrimSpace(block)
	return t
}

const landUseFeeAnswerNote = "Hệ thống tự chèn bảng kết quả này, khối Giả định và Công thức áp dụng vào cuối câu trả lời. " +
	"Trong câu trả lời nêu kết luận theo dòng \"Đọc kết quả\", căn cứ đã tra và việc kiểm tra miễn, giảm; không tự tính lại các số.\n"

var (
	landUseFeeRequired = []string{"dien_tich", "gia_dat_sau", "gia_dat_truoc"}
	landUseFeeOptional = []string{"han_muc_giao_dat_o", "ty_le_trong_han_muc", "ty_le_vuot_khong_qua_mot_lan", "ty_le_vuot_qua_mot_lan"}
)

func (t *CalculateLandUseFeeOnConversionTool) fail(msg string) (*types.ToolResult, error) {
	return &types.ToolResult{Success: false, Error: msg}, fmt.Errorf("%s", msg)
}

// Execute checks the figures, then calculates. A missing figure is never
// filled in.
func (t *CalculateLandUseFeeOnConversionTool) Execute(_ context.Context, args json.RawMessage) (*types.ToolResult, error) {
	values, missing, invalid, err := landCalcArgs(args, landUseFeeRequired, landUseFeeOptional)
	if err != nil {
		return t.fail(fmt.Sprintf("Không đọc được tham số: %v", err))
	}
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(args, &raw)
	var kind string
	if b, ok := raw["truong_hop"]; !ok || json.Unmarshal(b, &kind) != nil || strings.TrimSpace(kind) == "" {
		missing = append([]string{"truong_hop"}, missing...)
	}
	if len(missing) > 0 {
		return t.fail("Thiếu tham số bắt buộc: " + strings.Join(missing, ", ") +
			". Không tự giả định: hỏi người dùng (tỉnh/thành, nguồn gốc đất, diện tích) hoặc tìm bảng giá đất, hạn mức trong kho tri thức.")
	}
	if len(invalid) > 0 {
		return t.fail("Tham số phải là số (đơn vị đồng/m² cho giá đất, m² cho diện tích, phần trăm cho tỷ lệ): " + strings.Join(invalid, ", "))
	}
	result, err := datdai.CalculateConversionFee(datdai.ConversionInput{
		Case:          strings.TrimSpace(kind),
		Area:          values["dien_tich"],
		PriceAfter:    values["gia_dat_sau"],
		PriceBefore:   values["gia_dat_truoc"],
		Quota:         landOptValue(values, "han_muc_giao_dat_o"),
		RatioWithin:   landOptValue(values, "ty_le_trong_han_muc"),
		RatioUpToOnce: landOptValue(values, "ty_le_vuot_khong_qua_mot_lan"),
		RatioBeyond:   landOptValue(values, "ty_le_vuot_qua_mot_lan"),
	})
	if err != nil {
		return t.fail("Lỗi: " + err.Error())
	}
	block := strings.TrimSpace(result.Render())
	if t.formulaBlock != "" {
		block += "\n\n" + t.formulaBlock
	}
	data := map[string]interface{}{
		"truong_hop":              result.In.Case,
		"dien_tich":               result.In.Area,
		"chenh_lech_moi_m2":       result.UnitDiff,
		"tien_su_dung_dat":        result.Fee,
		"gia_dinh":                result.Assumptions,
		types.ToolDataAnswerBlock: block,
	}
	if result.In.Case == datdai.CaseGarden {
		data["tien_trong_han_muc"] = result.FeeWithin
		data["tien_vuot_khong_qua_mot_lan"] = result.FeeUpTo
		data["tien_vuot_qua_mot_lan"] = result.FeeBeyond
	}
	return &types.ToolResult{Success: true, Output: block + "\n\n" + landUseFeeAnswerNote, Data: data}, nil
}
