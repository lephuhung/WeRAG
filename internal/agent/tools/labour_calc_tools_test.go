package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type labourTool interface {
	Execute(ctx context.Context, args json.RawMessage) (*types.ToolResult, error)
}

func runLabour(t *testing.T, tool labourTool, args string) *types.ToolResult {
	t.Helper()
	res, err := tool.Execute(context.Background(), json.RawMessage(args))
	if err != nil {
		require.False(t, res.Success)
		require.NotEmpty(t, res.Error)
	}
	return res
}

func TestCalculateOvertimePayTool(t *testing.T) {
	tool := NewCalculateOvertimePayTool().WithFormulaBlock("Công thức áp dụng:\n- x: y")
	res := runLabour(t, tool, `{"loai_ngay":"ngay_thuong","tien_luong_thuc_tra":"10400000","so_gio_thuc_te":208,"so_gio_lam_them":4,"ty_le_lam_them":150}`)
	require.True(t, res.Success, res.Error)
	assert.Equal(t, 300000.0, res.Data["tien_luong_lam_them"])
	block, _ := res.Data[types.ToolDataAnswerBlock].(string)
	assert.Contains(t, block, "300.000 đ")
	assert.Contains(t, block, "Giả định:")
	assert.Contains(t, block, "Công thức áp dụng:")

	for _, args := range []string{
		`{"tien_luong_gio":50000,"so_gio_lam_them":4,"ty_le_lam_them":150}`,      // no day type
		`{"loai_ngay":"ngay_thuong","tien_luong_gio":50000,"so_gio_lam_them":4}`, // no rate: never a default
		`{"loai_ngay":"ngay_thuong","tien_luong_gio":"50.000","so_gio_lam_them":4,"ty_le_lam_them":150}`,
		`{"loai_ngay":"ngay_thuong","tien_luong_gio":50000,"so_gio_lam_dem":4}`, // night without its rate
		`not json`,
	} {
		assert.False(t, runLabour(t, tool, args).Success, args)
	}
}

func TestCalculateSeveranceAllowanceTool(t *testing.T) {
	tool := NewCalculateSeveranceAllowanceTool()
	res := runLabour(t, tool, `{"loai_tro_cap":"thoi_viec","tong_thoi_gian_lam_viec_thang":100,"thoi_gian_tham_gia_bhtn_thang":60,"thoi_gian_da_chi_tra_thang":0,"tien_luong_binh_quan":12000000,"muc_huong_moi_nam":0.5}`)
	require.True(t, res.Success, res.Error)
	assert.Equal(t, 21000000.0, res.Data["tro_cap"])
	assert.Equal(t, 3.5, res.Data["so_nam_tinh_tro_cap"])

	res = runLabour(t, tool, `{"loai_tro_cap":"mat_viec_lam","tong_thoi_gian_lam_viec_thang":18,"thoi_gian_tham_gia_bhtn_thang":0,"thoi_gian_da_chi_tra_thang":0,"tien_luong_binh_quan":12000000,"muc_huong_moi_nam":1,"so_thang_luong_toi_thieu":2}`)
	require.True(t, res.Success, res.Error)
	assert.Equal(t, 24000000.0, res.Data["tro_cap"])
	assert.Equal(t, true, res.Data["ap_dung_muc_toi_thieu"])

	for _, args := range []string{
		// the insured months are required: never assumed 0
		`{"loai_tro_cap":"thoi_viec","tong_thoi_gian_lam_viec_thang":100,"thoi_gian_da_chi_tra_thang":0,"tien_luong_binh_quan":12000000,"muc_huong_moi_nam":0.5}`,
		`{"loai_tro_cap":"thoi_viec","tong_thoi_gian_lam_viec_thang":100,"thoi_gian_tham_gia_bhtn_thang":0,"thoi_gian_da_chi_tra_thang":0,"tien_luong_binh_quan":12000000}`,
		`{"loai_tro_cap":"mat_viec_lam","tong_thoi_gian_lam_viec_thang":18,"thoi_gian_tham_gia_bhtn_thang":0,"thoi_gian_da_chi_tra_thang":0,"tien_luong_binh_quan":12000000,"muc_huong_moi_nam":1}`,
	} {
		assert.False(t, runLabour(t, tool, args).Success, args)
	}
}

func TestCalculateSocialInsuranceContributionTool(t *testing.T) {
	tool := NewCalculateSocialInsuranceContributionTool()
	res := runLabour(t, tool, `{"tien_luong_dong":10000000,"muc_tran_bhxh":50600000,"ty_le_bhxh_nld":8,"ty_le_bhxh_nsdld":17,"ty_le_tai_nan_lao_dong":0.5,"ty_le_bhyt_nld":1.5,"ty_le_bhyt_nsdld":3,"ty_le_bhtn_nld":1,"ty_le_bhtn_nsdld":1,"muc_tran_bhtn":106200000}`)
	require.True(t, res.Success, res.Error)
	assert.InDelta(t, 1050000, res.Data["tong_nguoi_lao_dong"], 1e-6)
	assert.InDelta(t, 2150000, res.Data["tong_nguoi_su_dung_ld"], 1e-6)

	for _, args := range []string{
		`{"tien_luong_dong":10000000,"ty_le_bhxh_nld":8,"ty_le_bhxh_nsdld":17}`, // no cap
		`{"tien_luong_dong":10000000,"muc_tran_bhxh":50600000,"ty_le_bhxh_nld":8}`,
		`{"tien_luong_dong":10000000,"muc_tran_bhxh":50600000,"ty_le_bhxh_nld":8,"ty_le_bhxh_nsdld":17,"ty_le_bhtn_nld":1,"ty_le_bhtn_nsdld":1}`,
	} {
		assert.False(t, runLabour(t, tool, args).Success, args)
	}
}

func TestLabourCalcToolsAreSelectableButNotDefault(t *testing.T) {
	names := []string{ToolCalculateOvertimePay, ToolCalculateSeveranceAllowance, ToolCalculateSocialInsuranceContribution}
	available := map[string]bool{}
	for _, def := range AvailableToolDefinitions() {
		available[def.Name] = true
	}
	for _, n := range names {
		assert.True(t, available[n], n)
		assert.NotContains(t, DefaultAllowedTools(), n)
		assert.True(t, IsCalculationTool(n), n)
	}
}
