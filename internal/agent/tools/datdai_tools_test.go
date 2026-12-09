package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func runLandTool(t *testing.T, tool interface {
	Execute(context.Context, json.RawMessage) (*types.ToolResult, error)
}, args string) (bool, string, map[string]interface{}) {
	t.Helper()
	res, err := tool.Execute(context.Background(), json.RawMessage(args))
	if res == nil {
		t.Fatalf("nil result (err %v)", err)
	}
	if res.Success != (err == nil) {
		t.Fatalf("success %v but err %v", res.Success, err)
	}
	if !res.Success {
		return false, res.Error, nil
	}
	return true, res.Output, res.Data
}

func TestPropertyTransferCostsTool(t *testing.T) {
	tool := NewCalculatePropertyTransferCostsTool().WithFormulaBlock("Công thức áp dụng:\n- x")
	ok, out, data := runLandTool(t, tool, `{"gia_hop_dong":2000000000,"dien_tich_dat":100,"don_gia_dat_bang_gia":"12000000",
		"gia_tri_nha_theo_ubnd":300000000,"ty_le_le_phi_truoc_ba":0.5,"thue_suat_tncn":2}`)
	if !ok {
		t.Fatal(out)
	}
	for _, want := range []string{"10.000.000 đ", "40.000.000 đ", "50.000.000 đ", "Giả định:", "Công thức áp dụng:"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	block, _ := data[types.ToolDataAnswerBlock].(string)
	if !strings.Contains(block, "Công thức áp dụng:") || strings.Contains(block, "Hệ thống tự chèn") {
		t.Errorf("answer block %q", block)
	}
	if data["tong_chi_phi"].(float64) != 50_000_000 {
		t.Errorf("data %v", data)
	}
}

func TestPropertyTransferCostsToolHasNoDefaults(t *testing.T) {
	ok, msg, _ := runLandTool(t, NewCalculatePropertyTransferCostsTool(),
		`{"gia_hop_dong":2000000000,"dien_tich_dat":100,"don_gia_dat_bang_gia":12000000,"gia_tri_nha_theo_ubnd":0}`)
	if ok || !strings.Contains(msg, "ty_le_le_phi_truoc_ba") || !strings.Contains(msg, "thue_suat_tncn") {
		t.Errorf("missing rates must be refused: %s", msg)
	}
	ok, msg, _ = runLandTool(t, NewCalculatePropertyTransferCostsTool(),
		`{"gia_hop_dong":"2 tỷ","dien_tich_dat":100,"don_gia_dat_bang_gia":12000000,"gia_tri_nha_theo_ubnd":0,"ty_le_le_phi_truoc_ba":0.5,"thue_suat_tncn":2}`)
	if ok || !strings.Contains(msg, "gia_hop_dong") {
		t.Errorf("words in a number must be refused: %s", msg)
	}
}

func TestLandUseFeeOnConversionTool(t *testing.T) {
	ok, out, data := runLandTool(t, NewCalculateLandUseFeeOnConversionTool(),
		`{"truong_hop":"vuon_ao_cung_thua_co_dat_o","dien_tich":300,"gia_dat_sau":5000000,"gia_dat_truoc":100000,
		"han_muc_giao_dat_o":120,"ty_le_trong_han_muc":30,"ty_le_vuot_khong_qua_mot_lan":50,"ty_le_vuot_qua_mot_lan":100}`)
	if !ok {
		t.Fatal(out)
	}
	if data["tien_su_dung_dat"].(float64) != 764_400_000 || !strings.Contains(out, "764.400.000 đ") {
		t.Errorf("data %v\n%s", data, out)
	}
	ok, out, _ = runLandTool(t, NewCalculateLandUseFeeOnConversionTool(),
		`{"truong_hop":"dat_nong_nghiep_duoc_giao_khong_thu_tien","dien_tich":200,"gia_dat_sau":5000000,"gia_dat_truoc":100000}`)
	if !ok || !strings.Contains(out, "980.000.000 đ") {
		t.Error(out)
	}
	ok, msg, _ := runLandTool(t, NewCalculateLandUseFeeOnConversionTool(), `{"dien_tich":200,"gia_dat_sau":5000000,"gia_dat_truoc":100000}`)
	if ok || !strings.Contains(msg, "truong_hop") {
		t.Errorf("case is required: %s", msg)
	}
	ok, msg, _ = runLandTool(t, NewCalculateLandUseFeeOnConversionTool(),
		`{"truong_hop":"vuon_ao_cung_thua_co_dat_o","dien_tich":300,"gia_dat_sau":5000000,"gia_dat_truoc":100000}`)
	if ok || !strings.Contains(msg, "han_muc_giao_dat_o") {
		t.Errorf("tier inputs are required: %s", msg)
	}
}
