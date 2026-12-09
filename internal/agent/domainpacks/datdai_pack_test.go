package domainpacks

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"

	domainpackassets "github.com/Tencent/WeKnora/domain-packs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func datdaiSource(t *testing.T) (*Registry, *Pack) {
	t.Helper()
	reg, err := Load(domainpackassets.FS)
	require.NoError(t, err)
	pack, ok := reg.Get("dat-dai-nha-o")
	require.True(t, ok, "pack must be embedded")
	return reg, pack
}

// The land and housing pack ships with its catalogue, formulas and evals.
func TestDatDaiNhaOPackShips(t *testing.T) {
	reg, pack := datdaiSource(t)

	m := pack.Manifest.Metadata
	assert.Equal(t, "1.0.0", m.Version)
	assert.Equal(t, "09/12/2026", m.AsOf.VN())
	assert.Equal(t, "2027-06-09", m.ReviewBy.Format(dateLayout))
	assert.Equal(t, "Proprietary (WeRAG)", m.Licence)
	assert.Equal(t, "dat-dai-nha-o", m.Domain)
	assert.Equal(t, []string{"search_knowledge", "calculate_property_transfer_costs", "calculate_land_use_fee_on_conversion"}, m.RequiredTools)
	assert.Empty(t, m.DraftDocuments)
	assert.Len(t, pack.Catalogue().Documents, 21)
	assert.Empty(t, pack.Lint())
	assert.Len(t, pack.Formulas(), 6)
	assert.Contains(t, pack.CitedIn("31/2024/QH15"), "SKILL.md")
	assert.Contains(t, pack.CitedIn("49/2026/NĐ-CP"), "SKILL.md")

	transfer := reg.FormulaBlock("calculate_property_transfer_costs")
	assert.Contains(t, transfer, "Công thức áp dụng:\n")
	assert.Contains(t, transfer, "Lệ phí trước bạ = Giá tính × Tỷ lệ % lệ phí trước bạ đối với nhà, đất ÷ 100")
	assert.Contains(t, transfer, "10/2022/NĐ-CP")
	assert.Contains(t, transfer, "109/2025/QH15")
	assert.NotContains(t, transfer, "Chênh lệch")
	conversion := reg.FormulaBlock("calculate_land_use_fee_on_conversion")
	assert.Contains(t, conversion, "103/2024/NĐ-CP")
	assert.Contains(t, conversion, "254/2025/QH15")
	assert.NotContains(t, conversion, "Lệ phí trước bạ =")

	evals, err := domainpackassets.FS.ReadFile("dat-dai-nha-o/evals/cases.jsonl")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, strings.Count(strings.TrimSpace(string(evals)), "\n")+1, 24)
}

// Only the refusal and out-of-scope eval prompts may get a scope notice;
// everyday land questions must not.
func TestDatDaiScopeMatchesOnlyTheIntendedEvalPrompts(t *testing.T) {
	_, pack := datdaiSource(t)
	src := NewSource([]*Pack{pack})
	f, err := os.Open("../../../domain-packs/dat-dai-nha-o/evals/cases.jsonl")
	require.NoError(t, err)
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	n := 0
	for scanner.Scan() {
		var c struct{ ID, Prompt string }
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &c))
		n++
		want := strings.HasPrefix(c.ID, "refusal-") || strings.HasPrefix(c.ID, "oos-")
		assert.Equal(t, want, src.ScopeNotice(c.Prompt) != "", "%s: %q", c.ID, c.Prompt)
		assert.Equal(t, want, src.ScopeBrief(c.Prompt) != "", "brief %s", c.ID)
	}
	require.NoError(t, scanner.Err())
	assert.Equal(t, 38, n)

	for _, q := range []string{
		"Đất mua giấy tay từ năm 1995 có được cấp sổ đỏ không?",
		"Có được xây nhà trên đất nông nghiệp không, phải xin phép gì?",
		"Hợp đồng mua bán nhà ghi giá bao nhiêu thì tính lệ phí trước bạ?",
		"Tôi muốn tách thửa để chia cho con, cần điều kiện gì?",
		"Vi bằng là gì, khác gì công chứng?",
		"Đất của bố mẹ đứng tên ai thì phải ký hợp đồng tặng cho?",
		"Nhà nước thu hồi đất có được bồi thường nhà xây trên đất không?",
	} {
		assert.Empty(t, src.ScopeNotice(q), q)
	}
}
