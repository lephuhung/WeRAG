package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

type xuphatTool interface {
	Execute(context.Context, json.RawMessage) (*types.ToolResult, error)
}

func runXuphat(t *testing.T, tool xuphatTool, args string) (bool, string, map[string]interface{}) {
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

func TestCalculateFineLevelToolComputes(t *testing.T) {
	block := "Công thức áp dụng:\n- Mức trung bình: x (căn cứ: Điều 23 15/2012/QH13)"
	ok, out, data := runXuphat(t, NewCalculateFineLevelTool().WithFormulaBlock(block),
		`{"muc_toi_thieu":4000000,"muc_toi_da":6000000,"doi_tuong":"to_chuc","he_so_doi_tuong":2,"so_tinh_tiet_giam_nhe":0,"so_tinh_tiet_tang_nang":1}`)
	if !ok {
		t.Fatal(out)
	}
	for _, want := range []string{"10.000.000 đ", "12.000.000 đ", "trên 10.000.000 đ và dưới 12.000.000 đ", "Giả định:", block, "Hệ thống tự chèn"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if data["muc_trung_binh"].(float64) != 10_000_000 || data["co_dinh"].(bool) {
		t.Errorf("data %v", data)
	}
	answer, _ := data[types.ToolDataAnswerBlock].(string)
	if !strings.Contains(answer, block) || strings.Contains(answer, "Hệ thống tự chèn") {
		t.Errorf("answer block:\n%s", answer)
	}
	if strings.Index(answer, "Giả định:") > strings.Index(answer, "Công thức áp dụng:") {
		t.Error("the assumptions come before the formulas")
	}
}

func TestCalculateFineLevelToolHasNoDefaults(t *testing.T) {
	ok, msg, _ := runXuphat(t, NewCalculateFineLevelTool(), `{"muc_toi_thieu":4000000,"muc_toi_da":6000000}`)
	if ok {
		t.Fatal("missing factor, subject and counts must fail")
	}
	for _, name := range []string{"he_so_doi_tuong", "doi_tuong", "so_tinh_tiet_giam_nhe", "so_tinh_tiet_tang_nang"} {
		if !strings.Contains(msg, name) {
			t.Errorf("message must name %s: %s", name, msg)
		}
	}
}

func TestCalculateFineLevelToolRejectsBadValues(t *testing.T) {
	for _, args := range []string{
		`{"muc_toi_thieu":"4 triệu","muc_toi_da":6000000,"doi_tuong":"ca_nhan","he_so_doi_tuong":1,"so_tinh_tiet_giam_nhe":0,"so_tinh_tiet_tang_nang":0}`,
		`{"muc_toi_thieu":"4.000.000","muc_toi_da":6000000,"doi_tuong":"ca_nhan","he_so_doi_tuong":1,"so_tinh_tiet_giam_nhe":0,"so_tinh_tiet_tang_nang":0}`,
		`{"muc_toi_thieu":6000000,"muc_toi_da":4000000,"doi_tuong":"ca_nhan","he_so_doi_tuong":1,"so_tinh_tiet_giam_nhe":0,"so_tinh_tiet_tang_nang":0}`,
		`{"muc_toi_thieu":4000000,"muc_toi_da":6000000,"doi_tuong":"ca_nhan","he_so_doi_tuong":1,"so_tinh_tiet_giam_nhe":1.5,"so_tinh_tiet_tang_nang":0}`,
		`{"muc_toi_thieu":4000000,"muc_toi_da":6000000,"doi_tuong":"ho","he_so_doi_tuong":1,"so_tinh_tiet_giam_nhe":0,"so_tinh_tiet_tang_nang":0}`,
		`{"muc_toi_thieu":4000000,"muc_toi_da":6000000,"doi_tuong":"ca_nhan","he_so_doi_tuong":0,"so_tinh_tiet_giam_nhe":0,"so_tinh_tiet_tang_nang":0}`,
		`not json`,
	} {
		if ok, _, _ := runXuphat(t, NewCalculateFineLevelTool(), args); ok {
			t.Errorf("%s: want failure", args)
		}
	}
}

func TestCalculateLateFinePaymentTool(t *testing.T) {
	ok, out, data := runXuphat(t, NewCalculateLateFinePaymentTool(), `{"so_tien_chua_nop":"5000000","ty_le_moi_ngay":0.05,"so_ngay_cham":20}`)
	if !ok {
		t.Fatal(out)
	}
	if data["tien_cham_nop"].(float64) != 50_000 || data["tong_phai_nop"].(float64) != 5_050_000 {
		t.Errorf("data %v", data)
	}
	if ok, msg, _ := runXuphat(t, NewCalculateLateFinePaymentTool(), `{"so_tien_chua_nop":5000000,"so_ngay_cham":20}`); ok || !strings.Contains(msg, "ty_le_moi_ngay") {
		t.Errorf("the daily rate has no default: %s", msg)
	}
	if ok, _, _ := runXuphat(t, NewCalculateLateFinePaymentTool(), `{"so_tien_chua_nop":5000000,"ty_le_moi_ngay":0.05,"so_ngay_cham":2.5}`); ok {
		t.Error("fractional days must fail")
	}
}

func TestXuphatToolsAreSelectableButNotDefault(t *testing.T) {
	for _, name := range []string{ToolCalculateFineLevel, ToolCalculateLateFinePayment} {
		found := false
		for _, def := range AvailableToolDefinitions() {
			found = found || def.Name == name
		}
		if !found {
			t.Errorf("%s must be in AvailableToolDefinitions", name)
		}
		for _, d := range DefaultAllowedTools() {
			if d == name {
				t.Errorf("%s must not be allowed by default", name)
			}
		}
	}
	for tool, n := range map[xuphatTool]int{NewCalculateFineLevelTool(): 6, NewCalculateLateFinePaymentTool(): 3} {
		var schema struct {
			Required []string `json:"required"`
		}
		params := tool.(interface{ Parameters() json.RawMessage }).Parameters()
		if err := json.Unmarshal(params, &schema); err != nil {
			t.Fatal(err)
		}
		if len(schema.Required) != n {
			t.Errorf("every parameter is required, got %v", schema.Required)
		}
	}
}
