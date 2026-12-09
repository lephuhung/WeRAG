package domainpacks

import (
	"bufio"
	"bytes"
	"encoding/json"
	"testing"

	domainpackassets "github.com/Tencent/WeKnora/domain-packs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const laodongPack = "lao-dong-bhxh"

// The lao-dong-bhxh pack ships, loads and keeps the contract the reconcile
// command and the eval suite rely on.
func TestLaoDongBHXHPackShips(t *testing.T) {
	reg, err := Load(domainpackassets.FS)
	require.NoError(t, err)
	pack, ok := reg.Get(laodongPack)
	require.True(t, ok, "pack must be embedded")

	m := pack.Manifest.Metadata
	assert.Equal(t, "1.0.0", m.Version)
	assert.Equal(t, "09/12/2026", m.AsOf.VN())
	assert.Equal(t, "2027-06-09", m.ReviewBy.Format(dateLayout))
	assert.Equal(t, "Proprietary (WeRAG)", m.Licence)
	assert.Equal(t, []string{"search_knowledge", "calculate_overtime_pay", "calculate_severance_allowance",
		"calculate_social_insurance_contribution"}, m.RequiredTools)
	assert.Empty(t, m.DraftDocuments)
	assert.Len(t, pack.Catalogue().Documents, 13)
	assert.Empty(t, pack.Lint())
	assert.Len(t, pack.Formulas(), 11)
	assert.Contains(t, pack.CitedIn("45/2019/QH14"), "SKILL.md")
	assert.Contains(t, pack.CitedIn("283/2026/NĐ-CP"), "SKILL.md")

	overtime := reg.FormulaBlock("calculate_overtime_pay")
	assert.Contains(t, overtime, "Công thức áp dụng:\n")
	assert.Contains(t, overtime, "(căn cứ: Điều 98 45/2019/QH14; Điều 55 145/2020/NĐ-CP)")
	severance := reg.FormulaBlock("calculate_severance_allowance")
	assert.Contains(t, severance, "tháng lẻ không quá nửa năm")
	insurance := reg.FormulaBlock("calculate_social_insurance_contribution")
	assert.Contains(t, insurance, "Điều 4 374/2025/NĐ-CP")
	assert.NotContains(t, insurance, "Doanh thu", "only this pack's formulas for its tools")

	evals, err := domainpackassets.FS.ReadFile(laodongPack + "/evals/cases.jsonl")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, bytes.Count(bytes.TrimSpace(evals), []byte("\n"))+1, 24)
}

// Only the refusal-* and oos-* eval prompts of the pack get a scope notice.
func TestLaoDongScopeMatchesOnlyTheIntendedEvalPrompts(t *testing.T) {
	reg, err := Load(domainpackassets.FS)
	require.NoError(t, err)
	pack, ok := reg.Get(laodongPack)
	require.True(t, ok)
	src := NewSource([]*Pack{pack})
	evals, err := domainpackassets.FS.ReadFile(laodongPack + "/evals/cases.jsonl")
	require.NoError(t, err)
	scanner := bufio.NewScanner(bytes.NewReader(evals))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	n, matched := 0, 0
	for scanner.Scan() {
		var c struct{ ID, Category, Prompt string }
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &c))
		n++
		want := c.Category == "refusal" || c.Category == "out_of_scope"
		got := src.ScopeNotice(c.Prompt) != ""
		assert.Equal(t, want, got, "%s: %q", c.ID, c.Prompt)
		if got {
			matched++
		}
	}
	assert.GreaterOrEqual(t, n, 24)
	assert.Equal(t, 8, matched)
	// everyday questions that must not match
	for _, q := range []string{
		"Công ty có được giữ bản sao căn cước của nhân viên không?",
		"Nhân viên nữ mang thai được nghỉ thai sản bao lâu?",
		"Hợp đồng dịch vụ và hợp đồng lao động khác nhau thế nào?",
		"Lương đóng bảo hiểm xã hội gồm những khoản nào?",
		"Người lao động nước ta làm việc tại công ty liên doanh có phải đóng BHTN không?",
		"Công ty chậm đóng bảo hiểm xã hội thì bị xử lý thế nào?",
	} {
		assert.Empty(t, src.ScopeNotice(q), q)
	}
}
