package domainpacks

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	domainpackassets "github.com/Tencent/WeKnora/domain-packs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const hopDongPack = "hop-dong-dan-su-thuong-mai"

func hopDongSource(t *testing.T) *Source {
	t.Helper()
	reg, err := Load(domainpackassets.FS)
	require.NoError(t, err)
	pack, ok := reg.Get(hopDongPack)
	require.True(t, ok)
	return NewSource([]*Pack{pack})
}

// The contract pack ships, loads and keeps the contract the reconcile
// command, the calculation tools and the eval suite rely on.
func TestHopDongPackShips(t *testing.T) {
	reg, err := Load(domainpackassets.FS)
	require.NoError(t, err)
	pack, ok := reg.Get(hopDongPack)
	require.True(t, ok, "pack must be embedded")

	m := pack.Manifest.Metadata
	assert.Equal(t, "1.0.0", m.Version)
	assert.Equal(t, "09/12/2026", m.AsOf.VN())
	assert.Equal(t, "2027-06-09", m.ReviewBy.Format(dateLayout))
	assert.Equal(t, "hop-dong", m.Domain)
	assert.Equal(t, []string{"search_knowledge", "calculate_contract_penalty", "calculate_late_payment_interest"}, m.RequiredTools)
	assert.Empty(t, m.DraftDocuments)
	assert.Len(t, pack.Catalogue().Documents, 11)
	assert.Empty(t, pack.Lint())
	assert.Len(t, pack.Formulas(), 5)
	assert.Contains(t, pack.CitedIn("91/2015/QH13"), "SKILL.md")
	assert.Contains(t, pack.CitedIn("27/2026/QH16"), "SKILL.md")

	penalty := reg.FormulaBlock("calculate_contract_penalty")
	assert.Contains(t, penalty, "Công thức áp dụng:\n")
	assert.Contains(t, penalty, "Tiền phạt theo thỏa thuận = Giá trị phần nghĩa vụ bị vi phạm × Tỷ lệ phạt thỏa thuận ÷ 100 (căn cứ: Điều 418 91/2015/QH13)")
	assert.Contains(t, penalty, "Điều 301 36/2005/QH11")
	interest := reg.FormulaBlock("calculate_late_payment_interest")
	assert.Contains(t, interest, "Số ngày cơ sở của năm")
	assert.Contains(t, interest, "Điều 468 91/2015/QH13")
	assert.NotContains(t, interest, "Tỷ lệ phạt")

	evals, err := domainpackassets.FS.ReadFile(hopDongPack + "/evals/cases.jsonl")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, bytes.Count(bytes.TrimSpace(evals), []byte("\n"))+1, 24)
}

// Of the pack's eval prompts, only the refusals and the out-of-scope ones
// may get a scope notice.
func TestHopDongScopeMatchesOnlyTheIntendedEvalPrompts(t *testing.T) {
	src := hopDongSource(t)
	f, err := os.Open("../../../domain-packs/" + hopDongPack + "/evals/cases.jsonl")
	require.NoError(t, err)
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	n, matched := 0, 0
	for scanner.Scan() {
		var c struct{ ID, Prompt string }
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &c))
		n++
		want := strings.HasPrefix(c.ID, "refusal-") || strings.HasPrefix(c.ID, "oos-")
		if want {
			matched++
		}
		assert.Equal(t, want, src.ScopeNotice(c.Prompt) != "", "%s: %q", c.ID, c.Prompt)
		assert.Equal(t, want, src.ScopeBrief(c.Prompt) != "", "brief %s", c.ID)
	}
	assert.GreaterOrEqual(t, n, 24)
	assert.Equal(t, 10, matched)
	// everyday contract questions that must not match
	for _, q := range []string{
		"Hợp đồng vay tiền giữa hai cá nhân có cần công chứng không?",
		"Thời hiệu khởi kiện tranh chấp hợp đồng mua bán là bao lâu?",
		"Hợp đồng đặt cọc mua nhà cần ghi những gì?",
		"Lãi suất chậm trả trong hợp đồng mua bán hàng hóa tính thế nào?",
		"Tôi muốn ký hợp đồng điện tử với khách hàng, cần lưu ý gì?",
		"Hợp đồng giả tạo thì có hiệu lực không?",
		"Thuế khi bán hàng có cần ghi trong hợp đồng không?",
		"Điều khoản phạt 8% trong hợp đồng thương mại có hợp lệ không?",
	} {
		assert.Empty(t, src.ScopeNotice(q), q)
	}
}
