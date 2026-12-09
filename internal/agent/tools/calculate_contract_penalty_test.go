package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runCalc(t *testing.T, tool interface {
	Execute(context.Context, json.RawMessage) (*types.ToolResult, error)
}, args string) *types.ToolResult {
	t.Helper()
	res, _ := tool.Execute(context.Background(), json.RawMessage(args))
	require.NotNil(t, res)
	return res
}

func TestContractPenaltyTool(t *testing.T) {
	tool := NewCalculateContractPenaltyTool().WithFormulaBlock("Công thức áp dụng:\n- x")
	assert.Equal(t, ToolCalculateContractPenalty, tool.Name())

	res := runCalc(t, tool, `{"gia_tri_vi_pham": "500000000", "ty_le_phat": 12, "muc_tran": 8, "can_cu_tran": "Điều 301 Luật Thương mại 36/2005/QH11"}`)
	require.True(t, res.Success, res.Error)
	assert.InDelta(t, 40_000_000.0, res.Data["tien_phat_ap_dung"], 1)
	assert.Equal(t, true, res.Data["vuot_tran"])
	block, _ := res.Data[types.ToolDataAnswerBlock].(string)
	assert.Contains(t, block, "Giả định:")
	assert.Contains(t, block, "Công thức áp dụng:")
	assert.Contains(t, res.Output, "không tự tính lại")

	res = runCalc(t, tool, `{"gia_tri_vi_pham": 200000000, "ty_le_phat": 15, "khong_ap_dung_tran": true}`)
	require.True(t, res.Success, res.Error)
	assert.InDelta(t, 30_000_000.0, res.Data["tien_phat_ap_dung"], 1)
	assert.NotContains(t, res.Data, "vuot_tran")

	for args, want := range map[string]string{
		`{"ty_le_phat": 5, "khong_ap_dung_tran": true}`:                                 "gia_tri_vi_pham",
		`{"gia_tri_vi_pham": 1e8, "ty_le_phat": 5}`:                                     "khong_ap_dung_tran",
		`{"gia_tri_vi_pham": "500 triệu", "ty_le_phat": 5, "khong_ap_dung_tran": true}`: "phải là số",
		`{"gia_tri_vi_pham": 1e8, "ty_le_phat": 5, "muc_tran": 8}`:                      "can_cu_tran",
		`{"gia_tri_vi_pham": 1e8, "ty_le_phat": 5, "khong_ap_dung_tran": "có"}`:         "true hoặc false",
	} {
		res := runCalc(t, tool, args)
		assert.False(t, res.Success, args)
		assert.Contains(t, res.Error, want, args)
	}
}

func TestLatePaymentInterestTool(t *testing.T) {
	tool := NewCalculateLatePaymentInterestTool()
	assert.Equal(t, ToolCalculateLatePaymentInterest, tool.Name())

	res := runCalc(t, tool, `{"so_tien_cham_tra": 100000000, "lai_suat_nam": 24, "so_ngay_cham_tra": 30, "so_ngay_co_so_nam": 365,
		"lai_suat_gioi_han": 20, "can_cu_gioi_han": "khoản 1 Điều 468 Bộ luật Dân sự 91/2015/QH13"}`)
	require.True(t, res.Success, res.Error)
	assert.InDelta(t, 328_767.12, res.Data["phan_vuot"], 0.01)
	assert.InDelta(t, 1_643_835.62, res.Data["tien_lai_ap_dung"], 0.01)
	assert.Contains(t, res.Data[types.ToolDataAnswerBlock], "Giả định:")

	res = runCalc(t, tool, `{"so_tien_cham_tra": 200000000, "lai_suat_nam": 10, "so_ngay_cham_tra": 45}`)
	assert.False(t, res.Success)
	assert.Contains(t, res.Error, "so_ngay_co_so_nam")

	res = runCalc(t, tool, `{"so_tien_cham_tra": 200000000, "lai_suat_nam": 10, "so_ngay_cham_tra": 45, "so_ngay_co_so_nam": 365, "lai_suat_gioi_han": 20}`)
	assert.False(t, res.Success)
	assert.Contains(t, res.Error, "can_cu_gioi_han")
}

func TestContractToolsAreCalculationToolsNotDefaults(t *testing.T) {
	for _, name := range []string{ToolCalculateContractPenalty, ToolCalculateLatePaymentInterest} {
		assert.True(t, IsCalculationTool(name), name)
		assert.NotContains(t, DefaultAllowedTools(), name)
		found := false
		for _, d := range AvailableToolDefinitions() {
			found = found || d.Name == name
		}
		assert.True(t, found, name)
	}
}
