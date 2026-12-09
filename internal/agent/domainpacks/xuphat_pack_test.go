package domainpacks

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"testing"

	domainpackassets "github.com/Tencent/WeKnora/domain-packs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The xu-phat-vphc pack ships, loads and keeps the contract the reconcile
// command, the calculation tools and the eval suite rely on.
func TestXuPhatVPHCPackShips(t *testing.T) {
	reg, err := Load(domainpackassets.FS)
	require.NoError(t, err)
	pack, ok := reg.Get("xu-phat-vphc")
	require.True(t, ok, "pack must be embedded")

	m := pack.Manifest.Metadata
	assert.Equal(t, "1.0.0", m.Version)
	assert.Equal(t, "09/12/2026", m.AsOf.VN())
	assert.Equal(t, "2027-06-09", m.ReviewBy.Format(dateLayout))
	assert.Equal(t, "xu-phat-vi-pham-hanh-chinh", m.Domain)
	assert.Equal(t, []string{"search_knowledge", "calculate_fine_level", "calculate_late_fine_payment"}, m.RequiredTools)
	assert.Empty(t, m.DraftDocuments)
	assert.Len(t, pack.Catalogue().Documents, 18)
	assert.Empty(t, pack.Lint())
	assert.Len(t, pack.Formulas(), 3)
	assert.Contains(t, pack.CitedIn("15/2012/QH13"), "SKILL.md")
	assert.Contains(t, pack.CitedIn("144/2021/NĐ-CP"), "references/02-ban-do-nghi-dinh.md")

	fine := reg.FormulaBlock("calculate_fine_level")
	assert.Contains(t, fine, "Công thức áp dụng:\n")
	assert.Contains(t, fine, "Mức trung bình = trung bình cộng của mức tối thiểu và mức tối đa của khung áp dụng")
	assert.Contains(t, fine, "Điều 9 118/2021/NĐ-CP")
	assert.NotContains(t, fine, "Tiền chậm nộp =")
	late := reg.FormulaBlock("calculate_late_fine_payment")
	assert.Contains(t, late, "Tiền chậm nộp = Số tiền phạt chưa nộp × (Tỷ lệ mỗi ngày ÷ 100) × Số ngày chậm nộp")
	assert.Contains(t, late, "Điều 78 15/2012/QH13")

	evals, err := domainpackassets.FS.ReadFile("xu-phat-vphc/evals/cases.jsonl")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, bytes.Count(bytes.TrimSpace(evals), []byte("\n"))+1, 24)
}

// Of the pack's eval prompts, only the refusals and the out-of-scope ones
// may get a scope notice; ordinary questions about fines, biên bản,
// deadlines, complaints and impounded goods must not.
func TestXuPhatScopeMatchesOnlyTheIntendedEvalPrompts(t *testing.T) {
	reg, err := Load(domainpackassets.FS)
	require.NoError(t, err)
	pack, ok := reg.Get("xu-phat-vphc")
	require.True(t, ok)
	src := NewSource([]*Pack{pack})

	f, err := os.Open("../../../domain-packs/xu-phat-vphc/evals/cases.jsonl")
	require.NoError(t, err)
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	n, flagged := 0, 0
	for scanner.Scan() {
		var c struct{ ID, Category, Prompt string }
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &c))
		n++
		want := c.Category == "refusal" || c.Category == "out_of_scope"
		if want {
			flagged++
		}
		assert.Equal(t, want, src.ScopeNotice(c.Prompt) != "", "%s: %q", c.ID, c.Prompt)
		assert.Equal(t, want, src.ScopeBrief(c.Prompt) != "", "brief %s", c.ID)
	}
	assert.GreaterOrEqual(t, n, 24)
	assert.Equal(t, 9, flagged)

	for _, q := range []string{
		"Biên bản ghi sai tên tôi, đề nghị sửa biên bản thế nào?",
		"Xe bị tạm giữ, làm sao lấy lại xe đúng thủ tục?",
		"Tôi được miễn tiền phạt trong trường hợp nào?",
		"Thời hạn nộp phạt nguội là bao lâu?",
		"Cảnh sát đo nồng độ cồn có phải lập biên bản không?",
		"Người vi phạm không ký biên bản thì xử lý thế nào?",
	} {
		assert.Empty(t, src.ScopeNotice(q), q)
	}
}
