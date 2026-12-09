package tools

// maxFunctionNameLength is the maximum length for a tool/function name
// imposed by the OpenAI API.
const maxFunctionNameLength = 64

// Tool names constants
const (
	// Capability-scoped MCP discovery and invocation; not tenant-selectable builtins.
	ToolDiscoverMCPTools = "discover_mcp_tools"
	ToolCallMCPTool      = "call_mcp_tool"
	ToolThinking         = "thinking"
	ToolTodoWrite        = "todo_write"
	// Knowledge retrieval surface. search_knowledge covers semantic, keyword
	// and hybrid retrieval over chunk-indexed knowledge bases; read_document
	// reads a document's metadata and chunks (by page, by chunk handle, or by
	// an in-document text search); list_documents browses one knowledge base.
	ToolSearchKnowledge = "search_knowledge"
	ToolReadDocument    = "read_document"
	ToolListDocuments   = "list_documents"
	// search_document_section resolves a Điều/Khoản/Điểm citation to the
	// chunks that hold it. It rides on read_document: registered whenever
	// that reader is, never chosen from an allowlist (see registerTools).
	ToolSearchDocumentSection = "search_document_section"
	ToolQueryKnowledgeGraph   = "query_knowledge_graph"
	ToolSearchConversations   = "search_conversations"
	ToolSearchMemory          = "search_memory"
	ToolDatabaseQuery         = "database_query"
	ToolDataAnalysis          = "data_analysis"
	ToolDataSchema            = "data_schema"
	ToolWebSearch             = "web_search"
	ToolWebFetch              = "web_fetch"
	// Unified reading: workspace access follows sandbox file capability;
	// skill resources follow SkillsEnabled and do not require a sandbox.
	ToolReadFile = "read_file"
	// Sandbox filesystem tools (only available when the sandbox backend
	// supports per-session files — Cube, E2B, Docker). list/read inspect
	// the session workspace; write creates text files so generated
	// scripts do not have to travel through a shell_exec heredoc; edit
	// patches an existing file without regenerating it.
	//
	// Deliberately absent from AvailableToolDefinitions and
	// DefaultAllowedTools, like search_memory and web_search: the sandbox
	// switch already decides whether a run has a workspace at all, and
	// registerSandboxFileTools registers these from that capability rather
	// than from the allowlist. A checkbox would have been a lie — clearing
	// it changed nothing.
	ToolListSandboxFiles = "list_sandbox_files"
	ToolWriteSandboxFile = "write_sandbox_file"
	ToolEditSandboxFile  = "edit_sandbox_file"
	// ToolWriteSkillFile / ToolEditSkillFile write the skill tree under
	// /opt/weknora/tenant/skills rather than /workspace, and exist only for
	// the built-in skill installer. They are scoped to the one skill being
	// installed; see internal/agent/tools/skill_file.go.
	//
	// Deliberately absent from AvailableToolDefinitions: these write the
	// shared snapshot image, so they are granted by install mode alone and
	// must not become selectable on a tenant-editable agent config.
	ToolWriteSkillFile = "write_skill_file"
	ToolEditSkillFile  = "edit_skill_file"
	// ToolShellExec lets the LLM execute ad-hoc shell commands inside the
	// current session's sandbox (dependency installs, environment probing).
	// Registered only when the resolved backend advertises the session shell
	// capability (Cube, E2B, Docker). The command never runs on the WeKnora host.
	//
	// Also absent from AvailableToolDefinitions: registerSandboxShellIfAllowed
	// keys it on SkillsEnabled (or install mode), so the shell follows the
	// skills switch and not a per-agent tool checkbox.
	ToolShellExec = "shell_exec"
	// Wiki-related tools (only available when wiki KBs are in scope)
	ToolWikiReadPage    = "wiki_read_page"
	ToolWikiWritePage   = "wiki_write_page"
	ToolWikiReplaceText = "wiki_replace_text"
	ToolWikiRenamePage  = "wiki_rename_page"
	ToolWikiDeletePage  = "wiki_delete_page"
	ToolWikiSearch      = "wiki_search"
	ToolWikiFlagIssue   = "wiki_flag_issue"
	ToolWikiReadIssue   = "wiki_read_issue"
	ToolWikiUpdateIssue = "wiki_update_issue"
	// Document-assistant tools work on the session's editable Word document
	// (DocumentWorkspace) and are registered only when the session has one.
	// The editing tools never write the file: they return an edit plan
	// (document_ops) that the editor plugin applies, undoable with Ctrl+Z.
	ToolReadDocumentOutline = "read_document_outline"
	ToolRewriteParagraphs   = "rewrite_paragraphs"
	ToolApplyFormatFixes    = "apply_format_fixes"
	ToolInsertParagraphs    = "insert_paragraphs"
	ToolMarkPassages        = "mark_passages"
	ToolCheckSpelling       = "check_spelling"
	// Illustrations: both propose a picture the user inserts from the chat.
	// draw_diagram needs no service; generate_illustration needs an image
	// MCP service (generate_image, e.g. Qwen-Image).
	ToolDrawDiagram          = "draw_diagram"
	ToolGenerateIllustration = "generate_illustration"
)

// AvailableTool defines a simple tool metadata used by settings APIs.
type AvailableTool struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// AvailableToolDefinitions returns the list of tools exposed to the UI.
// Keep this in sync with registered tools in this package.
func AvailableToolDefinitions() []AvailableTool {
	return []AvailableTool{
		{Name: ToolThinking, Label: "Suy nghĩ", Description: "Công cụ suy nghĩ linh hoạt và phản tư để giải quyết vấn đề"},
		{Name: ToolTodoWrite, Label: "Lập kế hoạch", Description: "Tạo kế hoạch nghiên cứu có cấu trúc"},
		{Name: ToolSearchKnowledge, Label: "Tìm trong kho tri thức", Description: "Tìm các đoạn trong kho tri thức theo ngữ nghĩa, từ khóa hoặc kết hợp"},
		{Name: ToolReadDocument, Label: "Đọc tài liệu", Description: "Đọc metadata và nội dung các đoạn của tài liệu, hỗ trợ phân trang và tìm trong văn bản"},
		{Name: ToolListDocuments, Label: "Duyệt danh sách tài liệu", Description: "Liệt kê tài liệu trong kho tri thức theo trang"},
		{Name: ToolQueryKnowledgeGraph, Label: "Truy vấn đồ thị tri thức", Description: "Truy vấn quan hệ từ đồ thị tri thức"},
		{
			Name:        ToolSearchConversations,
			Label:       "Xem lại trò chuyện trước",
			Description: "Tìm nội dung đã trao đổi trong các cuộc trò chuyện trước của chính người dùng",
		},
		{Name: ToolDatabaseQuery, Label: "Truy vấn cơ sở dữ liệu", Description: "Truy vấn thông tin trong cơ sở dữ liệu"},
		{Name: ToolDataAnalysis, Label: "Phân tích dữ liệu", Description: "Hiểu tệp dữ liệu và thực hiện phân tích dữ liệu"},
		{Name: ToolDataSchema, Label: "Xem metadata dữ liệu", Description: "Lấy metadata của tệp bảng tính"},
		{Name: ToolWikiReadPage, Label: "Đọc trang Wiki", Description: "Đọc nội dung trang Wiki chỉ định"},
		{Name: ToolWikiSearch, Label: "Tìm trong Wiki", Description: "Tìm trang trong Wiki"},
		{Name: ToolWikiFlagIssue, Label: "Đánh dấu vấn đề Wiki", Description: "Đánh dấu lỗi sự kiện hoặc xung đột gộp trong trang"},
		{Name: ToolWikiWritePage, Label: "Tạo/ghi đè Wiki", Description: "Tạo trang mới hoặc ghi đè toàn bộ trang có sẵn"},
		{Name: ToolWikiReplaceText, Label: "Thay thế cục bộ Wiki", Description: "Thay thế đoạn văn bản cụ thể trong trang Wiki"},
		{Name: ToolWikiRenamePage, Label: "Đổi tên Wiki", Description: "Đổi tên trang Wiki và tự động cập nhật liên kết liên quan"},
		{Name: ToolWikiDeletePage, Label: "Xóa Wiki", Description: "Xóa trang Wiki và tự động dọn liên kết hỏng liên quan"},
		{Name: ToolWikiReadIssue, Label: "Xem vấn đề Wiki", Description: "Xem chi tiết một vấn đề của trang Wiki"},
		{Name: ToolWikiUpdateIssue, Label: "Cập nhật trạng thái vấn đề Wiki", Description: "Cập nhật trạng thái một vấn đề của trang Wiki"},
		{
			Name:        ToolReadDocumentOutline,
			Label:       "Đọc dàn ý văn bản",
			Description: "Liệt kê các đoạn của tài liệu Word đang soạn thảo kèm thành phần thể thức và định dạng",
		},
		{
			Name:        ToolApplyFormatFixes,
			Label:       "Chuẩn hóa thể thức",
			Description: "Sửa phông, cỡ chữ, căn lề, khổ giấy theo Nghị định 30/2020 ngay trong trình soạn thảo",
		},
		{
			Name:        ToolRewriteParagraphs,
			Label:       "Viết lại đoạn văn",
			Description: "Viết lại đoạn văn người dùng đã bôi đen trong trình soạn thảo",
		},
		{
			Name:        ToolInsertParagraphs,
			Label:       "Chèn đoạn văn",
			Description: "Chèn đoạn văn mới (ví dụ Nơi nhận, Căn cứ) vào tài liệu đang soạn thảo",
		},
		{
			Name:        ToolCheckSpelling,
			Label:       "Kiểm tra chính tả",
			Description: "Soát lỗi chính tả, lỗi gõ, sai dấu trong tài liệu đang soạn thảo và gạch chân, không sửa nội dung",
		},
		{
			Name:        ToolMarkPassages,
			Label:       "Đánh dấu đoạn cần xem lại",
			Description: "Gạch chân hoặc tô màu chỗ cần xem lại trong tài liệu, không sửa nội dung",
		},
		{
			Name:        ToolDrawDiagram,
			Label:       "Vẽ sơ đồ",
			Description: "Vẽ sơ đồ quy trình, sơ đồ tổ chức, dòng thời gian từ nội dung văn bản; người dùng bấm để chèn vào tài liệu",
		},
		{
			Name:        ToolGenerateIllustration,
			Label:       "Tạo hình minh họa",
			Description: "Tạo hình minh họa bằng mô hình sinh ảnh (dịch vụ MCP generate_image, ví dụ Qwen-Image); người dùng bấm để chèn vào tài liệu",
		},
		{
			Name:        ToolCompareTaxMethods,
			Label:       "So sánh phương pháp thuế TNDN",
			Description: "Tính thuế TNDN theo % doanh thu và theo lợi nhuận kê khai, kèm điểm hòa vốn và giả định (bộ kỹ năng opc-vn-business-law)",
		},
		{
			Name:        ToolCalculateHouseholdTax,
			Label:       "Tính thuế hộ kinh doanh",
			Description: "Tính thuế GTGT và TNCN của hộ kinh doanh theo % doanh thu và trên lợi nhuận, kèm mức giảm thuế, hòa vốn và giả định (bộ kỹ năng opc-vn-business-law)",
		},
		{
			Name:        ToolCalculateContractPenalty,
			Label:       "Tính phạt vi phạm hợp đồng",
			Description: "Tính tiền phạt vi phạm theo tỷ lệ thỏa thuận, so với mức trần của luật áp dụng, kèm giả định (bộ kỹ năng hop-dong-dan-su-thuong-mai)",
		},
		{
			Name:        ToolCalculateLatePaymentInterest,
			Label:       "Tính lãi chậm trả",
			Description: "Tính lãi chậm trả theo lãi suất năm và số ngày chậm, so với lãi suất giới hạn, kèm giả định (bộ kỹ năng hop-dong-dan-su-thuong-mai)",
		},
		{
			Name:        ToolCalculateOvertimePay,
			Label:       "Tính tiền lương làm thêm giờ",
			Description: "Tính tiền lương làm thêm giờ, phần trả thêm khi làm đêm và làm thêm giờ ban đêm theo tỷ lệ tra được, kèm giả định (bộ kỹ năng lao-dong-bhxh)",
		},
		{
			Name:        ToolCalculateSeveranceAllowance,
			Label:       "Tính trợ cấp thôi việc, mất việc làm",
			Description: "Tính thời gian tính trợ cấp và trợ cấp thôi việc hoặc mất việc làm theo tiền lương bình quân, kèm giả định (bộ kỹ năng lao-dong-bhxh)",
		},
		{
			Name:        ToolCalculateSocialInsuranceContribution,
			Label:       "Tính tiền đóng BHXH, BHYT, BHTN",
			Description: "Tính số tiền đóng bảo hiểm xã hội, y tế, thất nghiệp hằng tháng của người lao động và người sử dụng lao động theo mức trần và tỷ lệ tra được (bộ kỹ năng lao-dong-bhxh)",
		},
		{
			Name:        ToolCalculateFineLevel,
			Label:       "Tính mức phạt tiền trong khung",
			Description: "Mức trung bình của khung tiền phạt, khoảng còn được chọn theo tình tiết giảm nhẹ, tăng nặng, quy đổi cá nhân – tổ chức, kèm giả định (bộ kỹ năng xu-phat-vphc)",
		},
		{
			Name:        ToolCalculateLateFinePayment,
			Label:       "Tính tiền chậm nộp phạt",
			Description: "Tiền chậm nộp phạt vi phạm hành chính theo số tiền chưa nộp, tỷ lệ mỗi ngày và số ngày chậm, kèm giả định (bộ kỹ năng xu-phat-vphc)",
		},
		{
			Name:        ToolCalculatePropertyTransferCosts,
			Label:       "Tính chi phí sang tên nhà đất",
			Description: "Tính lệ phí trước bạ và thuế TNCN khi chuyển nhượng nhà, đất trên giá hợp đồng hoặc giá nhà nước, kèm giả định (bộ kỹ năng dat-dai-nha-o)",
		},
		{
			Name:        ToolCalculateLandUseFeeOnConversion,
			Label:       "Tính tiền sử dụng đất khi chuyển mục đích",
			Description: "Tính tiền sử dụng đất khi hộ gia đình, cá nhân chuyển đất nông nghiệp, đất vườn ao sang đất ở theo bảng giá đất, kèm giả định (bộ kỹ năng dat-dai-nha-o)",
		},
	}
}

// DefaultAllowedTools returns the default allowed tools list.
func DefaultAllowedTools() []string {
	return []string{
		ToolSearchKnowledge,
		ToolReadDocument,
		ToolListDocuments,
		// Looking up what this user asked before is only ever a read of their
		// own history, and it is what lets "cấu hình lần trước bạn đưa tôi" resolve at all
		// without stuffing every past conversation into the context window.
		ToolSearchConversations,
		// ToolSearchMemory is deliberately absent here and from
		// AvailableToolDefinitions. Like web_search it is not chosen from this
		// list at all: registerTools injects it whenever the workspace, the
		// user and the agent all allow memory, and strips it whenever they do
		// not. Adding it here would let a stale allowlist decide something the
		// memory switches already decide.
		// Graph, SQL, data analysis and explicit planning are opt-in. Existing
		// agents keep their explicit allowlists; domain presets select extras.
	}
}

// KnowledgeScopedTools are the tools a turn without any knowledge scope does
// not get: registerTools strips them, and the domain-pack save check counts
// them as missing for an agent with no knowledge base. todo_write goes too
// when web search is also off (not useful for simple chat).
func KnowledgeScopedTools(webSearchEnabled bool) []string {
	scoped := []string{
		ToolSearchKnowledge,
		ToolReadDocument,
		ToolListDocuments,
		ToolSearchDocumentSection,
		ToolQueryKnowledgeGraph,
		ToolDatabaseQuery,
		ToolDataAnalysis,
		ToolDataSchema,
		// Wiki tools also require at least one KB in scope.
		ToolWikiReadPage,
		ToolWikiSearch,
		ToolWikiFlagIssue,
		ToolWikiWritePage,
		ToolWikiReplaceText,
		ToolWikiRenamePage,
		ToolWikiDeletePage,
		ToolWikiReadIssue,
		ToolWikiUpdateIssue,
	}
	if !webSearchEnabled {
		scoped = append(scoped, ToolTodoWrite)
	}
	return scoped
}

// Retired tool identifiers are retained only for decoding existing histories
// and ignoring obsolete allowlist entries. They have no implementation or
// registration path and are never offered in model tool schemas.
const (
	LegacyToolExecuteSkillScript = "execute_skill_script"
	LegacyToolReadSkill          = "read_skill"
	LegacyToolReadSandboxFile    = "read_sandbox_file"
	// The pre-consolidation knowledge retrieval surface. knowledge_search and
	// grep_chunks were folded into search_knowledge (mode=semantic|keyword|
	// hybrid); list_knowledge_chunks, get_document_info and
	// wiki_read_source_doc were folded into read_document.
	LegacyToolKnowledgeSearch     = "knowledge_search"
	LegacyToolGrepChunks          = "grep_chunks"
	LegacyToolListKnowledgeChunks = "list_knowledge_chunks"
	LegacyToolGetDocumentInfo     = "get_document_info"
	LegacyToolWikiReadSourceDoc   = "wiki_read_source_doc"
)

// legacyToolSuccessors maps retired allowlist entries to the tool that now
// provides the capability. Stored agent configurations, presets and API
// callers keep working without a data migration: NormalizeAllowedTools maps
// them at registration time.
var legacyToolSuccessors = map[string]string{
	LegacyToolKnowledgeSearch:     ToolSearchKnowledge,
	LegacyToolGrepChunks:          ToolSearchKnowledge,
	LegacyToolListKnowledgeChunks: ToolReadDocument,
	LegacyToolGetDocumentInfo:     ToolReadDocument,
	LegacyToolWikiReadSourceDoc:   ToolReadDocument,
}

// SuccessorToolName returns the current tool that replaces a retired
// allowlist entry, or name itself when it is not retired.
func SuccessorToolName(name string) string {
	if successor, ok := legacyToolSuccessors[name]; ok {
		return successor
	}
	return name
}

// IsLegacyRetrievalTool reports whether name is a retired knowledge retrieval
// tool that NormalizeAllowedTools rewrites to its successor.
func IsLegacyRetrievalTool(name string) bool {
	_, ok := legacyToolSuccessors[name]
	return ok
}

// NormalizeAllowedTools rewrites retired tool names in an allowlist to their
// successors and drops duplicates while preserving first-seen order.
func NormalizeAllowedTools(allowed []string) []string {
	if len(allowed) == 0 {
		return allowed
	}
	seen := make(map[string]struct{}, len(allowed))
	out := make([]string, 0, len(allowed))
	for _, name := range allowed {
		name = SuccessorToolName(name)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// RetiredToolReplacement tells the model how to replace a removed tool.
// Empty when name was never a WeKnora tool.
func RetiredToolReplacement(name string) string {
	switch name {
	case LegacyToolExecuteSkillScript:
		return "execute_skill_script is no longer available; use shell_exec(skill_name=..., command=...) to run skill scripts"
	case LegacyToolReadSkill:
		return `read_skill is no longer available; use read_file(path="skill://<name>/<file_path or SKILL.md>")`
	case LegacyToolReadSandboxFile:
		return "read_sandbox_file is no longer available; use read_file(path=...)"
	case LegacyToolKnowledgeSearch:
		return "knowledge_search is no longer available; use search_knowledge(query=..., mode=\"semantic\"|\"hybrid\")"
	case LegacyToolGrepChunks:
		return "grep_chunks is no longer available; use search_knowledge(query=..., mode=\"keyword\") for exact " +
			"terms, or read_document(id=dN, query=...) to search inside one document"
	case LegacyToolListKnowledgeChunks:
		return "list_knowledge_chunks is no longer available; use read_document(id=dN or cN, offset=..., limit=...)"
	case LegacyToolGetDocumentInfo:
		return "get_document_info is no longer available; read_document(id=dN) returns the document metadata " +
			"with its first page"
	case LegacyToolWikiReadSourceDoc:
		return "wiki_read_source_doc is no longer available; use read_document(id=dN, query=... or offset=...)"
	default:
		return ""
	}
}
