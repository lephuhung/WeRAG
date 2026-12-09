/* "Connect an agent (MCP)": the connection snippets for each MCP client and
 * where the person's package stands for MCP calls. Pure, so it runs under
 * `node --experimental-strip-types --test lib/mcp-connect.test.ts`. */
import type { UsageSummary } from "./api/usage.ts";

/** Name the server is registered under in each client. */
export const MCP_SERVER_NAME = "werag";
/** Stands in for the token until the person creates one on this page. */
export const MCP_TOKEN_PLACEHOLDER = "<token>";

/** The personal MCP address of this site: origin + "/mcp". */
export function mcpEndpointURL(origin: string): string {
  return `${origin.replace(/\/+$/, "")}/mcp`;
}

/** The Authorization header value. */
export function mcpBearer(token: string | null | undefined): string {
  return `Bearer ${token || MCP_TOKEN_PLACEHOLDER}`;
}

/** Claude Code: one command. */
export function claudeCodeCommand(url: string, token?: string | null): string {
  return `claude mcp add --transport http ${MCP_SERVER_NAME} ${url} --header "Authorization: ${mcpBearer(token)}"`;
}

/** Claude Code with sign-in: no token; Claude Code opens the sign-in page
 * when the person picks "Authenticate" under /mcp. */
export function claudeCodeSignInCommand(url: string): string {
  return `claude mcp add --transport http ${MCP_SERVER_NAME} ${url}`;
}

/** Cursor: ~/.cursor/mcp.json. */
export function cursorConfig(url: string, token?: string | null): string {
  return JSON.stringify(
    { mcpServers: { [MCP_SERVER_NAME]: { url, headers: { Authorization: mcpBearer(token) } } } },
    null,
    2,
  );
}

/** Google Antigravity: mcp_config.json. Remote servers take `serverUrl`;
 * we never emit `url`: only some Antigravity docs accept it. */
export function antigravityConfig(url: string, token?: string | null): string {
  return JSON.stringify(
    { mcpServers: { [MCP_SERVER_NAME]: { serverUrl: url, headers: { Authorization: mcpBearer(token) } } } },
    null,
    2,
  );
}

/** Antigravity with sign-in: no headers; it runs OAuth + PKCE itself
 * (we support client metadata documents and dynamic registration). */
export function antigravitySignInConfig(url: string): string {
  return JSON.stringify({ mcpServers: { [MCP_SERVER_NAME]: { serverUrl: url } } }, null, 2);
}

/** VS Code: .vscode/mcp.json. */
export function vscodeConfig(url: string, token?: string | null): string {
  return JSON.stringify(
    { servers: { [MCP_SERVER_NAME]: { type: "http", url, headers: { Authorization: mcpBearer(token) } } } },
    null,
    2,
  );
}

/** The tools a personal token lists, in the backend's order
 * (internal/types/mcp_endpoint_tools.go mcpPersonalTools). */
export const MCP_PERSONAL_TOOLS = [
  "list_knowledge_bases",
  "search_knowledge",
  "grep_chunks",
  "list_documents",
  "read_document",
  "legal_check_status",
  "legal_find_related",
  "legal_catalog_search",
] as const;

/** A curl call to tools/list: proves the token works before any restart.
 * tools/list is not a tool call, so it is not charged. */
export function mcpCheckCommand(url: string, token?: string | null): string {
  return (
    `curl -sS -X POST '${url}' -H 'Authorization: ${mcpBearer(token)}' ` +
    `-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' ` +
    `-d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`
  );
}

export type AgentPromptLocale = "en" | "vi";

/* The sentences of the agent message. They live here, not in i18n.tsx, so
 * the whole message is testable in both locales; commands, JSON, tool and
 * header names are inserted verbatim. */
const AGENT_PROMPT_TEXT: Record<
  AgentPromptLocale,
  {
    intro: (name: string) => string;
    noToken: string;
    factsTitle: string;
    installTitle: string;
    claudeCode: string;
    cursor: string;
    antigravity: string;
    vscode: string;
    other: string;
    verifyTitle: string;
    tools: (n: number, names: string) => string;
    restart: string;
    curl: string;
    secretTitle: string;
    secret: string[];
    rulesTitle: string;
    refusalTitle: string;
    refusal: string;
  }
> = {
  en: {
    intro: (name) =>
      `Connect yourself to the MCP server "${name}", then use it whenever I ask you to look something up. It searches ` +
      `the knowledge bases I may read and Vietnamese legal documents; it only retrieves, you write the answer with your own model.`,
    noToken: `The token is not filled in yet (<token>): ask me for it before installing anything.`,
    factsTitle: "1. Connection",
    installTitle: "2. Install it, depending on the tool you are running in",
    claudeCode: "Claude Code: run this command:",
    cursor: "Cursor: merge this JSON into ~/.cursor/mcp.json, keeping any other servers already there:",
    antigravity:
      "Google Antigravity: merge this JSON into Antigravity's mcp_config.json, keeping any other servers already there. " +
      "Find the file instead of guessing: use the one that already exists among ~/.gemini/config/mcp_config.json and " +
      "~/.gemini/antigravity/mcp_config.json, or the path I get from Copy Config File Path. The field must be serverUrl, not url. " +
      "A workspace file .agents/mcp_config.json belongs to the project and may be committed to git: tell me first and use the global file instead. " +
      "After saving, reload the MCP servers or Antigravity so it reads the change:",
    vscode:
      "VS Code: merge this JSON into .vscode/mcp.json. That file belongs to the project and may be committed to git: " +
      "tell me first and suggest VS Code's user-level MCP configuration instead.",
    other:
      "Any other client: add a Streamable HTTP MCP server with the URL and header above, following that client's own " +
      "documentation. Do not guess commands or syntax.",
    verifyTitle: "3. Check",
    tools: (n, names) => `After installing, list the server's tools. It must show exactly these ${n}: ${names}.`,
    restart: "If the tools only appear after the session is restarted or reloaded, tell me so; do not pretend the connection is ready.",
    curl: "To check right now that the token works, without a restart, run this (this call is not charged):",
    secretTitle: "4. Keep the token secret",
    secret: [
      "Do not print the token back in your answers.",
      "Do not write it into a file that is committed to git; for a project-level config, tell me and suggest the user-level config instead.",
    ],
    rulesTitle: "5. How to use it",
    refusalTitle: "6. If the server refuses",
    refusal:
      "If a call returns a refusal (package ended, quota used up, daily cap reached), report the message to me as it is and stop retrying.",
  },
  vi: {
    intro: (name) =>
      `Hãy tự kết nối với máy chủ MCP "${name}", rồi dùng nó mỗi khi tôi nhờ tra cứu. Máy chủ này tìm trong các kho ` +
      `tri thức tôi được đọc và văn bản pháp luật Việt Nam; nó chỉ trả dữ liệu, bạn tự viết câu trả lời bằng mô hình của mình.`,
    noToken: `Token chưa được điền (<token>): hãy hỏi tôi token trước khi cài đặt.`,
    factsTitle: "1. Thông tin kết nối",
    installTitle: "2. Cài đặt, tùy công cụ bạn đang chạy trong đó",
    claudeCode: "Claude Code: chạy lệnh sau:",
    cursor: "Cursor: gộp đoạn JSON này vào ~/.cursor/mcp.json, giữ nguyên các máy chủ đã có:",
    antigravity:
      "Google Antigravity: gộp đoạn JSON này vào tệp mcp_config.json của Antigravity, giữ nguyên các máy chủ đã có. " +
      "Hãy tìm tệp thay vì đoán: dùng tệp đã có trong hai đường dẫn ~/.gemini/config/mcp_config.json và " +
      "~/.gemini/antigravity/mcp_config.json, hoặc đường dẫn tôi lấy được bằng nút Copy Config File Path. Trường phải là serverUrl, không phải url. " +
      "Tệp .agents/mcp_config.json trong workspace thuộc dự án và có thể bị commit lên git: hãy báo tôi trước và dùng tệp toàn cục. " +
      "Sau khi lưu, hãy tải lại các máy chủ MCP hoặc Antigravity để nó đọc thay đổi:",
    vscode:
      "VS Code: gộp đoạn JSON này vào .vscode/mcp.json. Tệp này thuộc dự án và có thể bị commit lên git: " +
      "hãy báo tôi trước và đề nghị dùng cấu hình MCP cấp người dùng của VS Code.",
    other:
      "Công cụ khác: thêm một máy chủ MCP kiểu Streamable HTTP với URL và header ở trên, theo tài liệu của chính công cụ đó. " +
      "Đừng đoán lệnh hay cú pháp.",
    verifyTitle: "3. Kiểm tra",
    tools: (n, names) => `Sau khi cài, liệt kê công cụ của máy chủ. Phải có đúng ${n} công cụ: ${names}.`,
    restart: "Nếu công cụ chỉ hiện sau khi khởi động lại hoặc tải lại phiên, hãy nói rõ với tôi; đừng giả vờ là đã kết nối xong.",
    curl: "Để kiểm tra ngay token có dùng được không, không cần khởi động lại, hãy chạy lệnh sau (lần gọi này không bị tính phí):",
    secretTitle: "4. Giữ bí mật token",
    secret: [
      "Không in lại token trong câu trả lời.",
      "Không ghi token vào tệp được commit lên git; với cấu hình cấp dự án, hãy báo tôi và đề nghị dùng cấu hình cấp người dùng.",
    ],
    rulesTitle: "5. Cách tra cứu",
    refusalTitle: "6. Khi máy chủ từ chối",
    refusal:
      "Nếu một lần gọi bị từ chối (gói đã hết hạn, hết hạn mức, hết hạn mức trong ngày), hãy báo nguyên văn thông báo đó cho tôi và dừng, không thử lại.",
  },
};

const fence = (body: string, lang = "") => "```" + lang + "\n" + body + "\n```";

/** One message the person pastes into their agent so it connects itself:
 * facts, install per client (the same snippets as the per-client tabs),
 * checks, token secrecy, usage rules and what to do on a refusal. `rules`
 * is the page's rules text (mcpc.rulesText), passed in to keep this pure. */
export function agentConnectPrompt(opts: {
  url: string;
  token?: string | null;
  locale: AgentPromptLocale;
  rules: string;
}): string {
  const { url, token, rules } = opts;
  const s = AGENT_PROMPT_TEXT[opts.locale] ?? AGENT_PROMPT_TEXT.en;
  const parts = [s.intro(MCP_SERVER_NAME)];
  if (!token) parts.push(s.noToken);
  parts.push(
    [s.factsTitle, `- URL: ${url}`, "- Transport: Streamable HTTP", `- Header: Authorization: ${mcpBearer(token)}`].join("\n"),
    [
      s.installTitle,
      `- ${s.claudeCode}`,
      fence(claudeCodeCommand(url, token), "sh"),
      `- ${s.cursor}`,
      fence(cursorConfig(url, token), "json"),
      `- ${s.antigravity}`,
      fence(antigravityConfig(url, token), "json"),
      `- ${s.vscode}`,
      fence(vscodeConfig(url, token), "json"),
      `- ${s.other}`,
    ].join("\n"),
    [
      s.verifyTitle,
      `- ${s.tools(MCP_PERSONAL_TOOLS.length, MCP_PERSONAL_TOOLS.join(", "))}`,
      `- ${s.restart}`,
      `- ${s.curl}`,
      fence(mcpCheckCommand(url, token), "sh"),
    ].join("\n"),
    [s.secretTitle, ...s.secret.map((l) => `- ${l}`)].join("\n"),
    [s.rulesTitle, rules.trim()].join("\n"),
    [s.refusalTitle, s.refusal].join("\n"),
  );
  return parts.join("\n\n");
}

/** Why calls are (or would be) refused; "ok" = they go through. Mirrors
 * the backend's CheckMCPCall. */
export type MCPPackageReason =
  | "ok"
  | "noPackage"
  | "expired"
  | "noSeat"
  | "limitReached"
  | "dailyCapReached";

export interface MCPPackageStatus {
  reason: MCPPackageReason;
  /** usage.enforce: with it off nothing is refused (testing only). */
  enforced: boolean;
  /** Calls would be refused right now. */
  refused: boolean;
  multiplier: number;
  /** Charged tokens a day; 0 = no cap. */
  dailyCap: number;
  /** What is left of the daily cap today; null without a cap. */
  leftToday: number | null;
  today: { calls: number; charged: number };
  month: { calls: number; charged: number };
}

/** Where the person stands for MCP calls, from GET /me/usage. MCP is in
 * every package (like the Word add-in): only the package itself and the
 * optional daily cap (mcp.daily_tokens) can refuse. */
export function mcpPackageStatus(summary: UsageSummary | null | undefined): MCPPackageStatus {
  const ent = summary?.entitlement ?? null;
  const features = ent?.features ?? {};
  const dailyCap = Math.max(0, Math.floor(features["mcp.daily_tokens"] ?? 0));
  const day = summary?.user?.today;
  const mon = summary?.user?.month;
  const today = { calls: day?.mcp_calls ?? 0, charged: day?.mcp_charged_tokens ?? 0 };
  const month = { calls: mon?.mcp_calls ?? 0, charged: mon?.mcp_charged_tokens ?? 0 };
  const leftToday = dailyCap > 0 ? Math.max(0, dailyCap - today.charged) : null;

  let reason: MCPPackageReason = "ok";
  if (!ent) reason = "noPackage";
  else if (ent.expired) reason = "expired";
  else if (ent.mode === "seat" && !ent.has_seat) reason = "noSeat";
  else if (ent.limits?.some((l) => l.exhausted)) reason = "limitReached";
  else if (dailyCap > 0 && today.charged >= dailyCap) reason = "dailyCapReached";

  const enforced = summary?.enforced !== false;
  const multiplier = summary?.mcp_token_multiplier && summary.mcp_token_multiplier > 0 ? summary.mcp_token_multiplier : 2;
  return {
    reason,
    enforced,
    refused: enforced && reason !== "ok",
    multiplier,
    dailyCap,
    leftToday,
    today,
    month,
  };
}

/** Expiry choices of the create form, in days (0 = no expiry). */
export const MCP_TOKEN_EXPIRY_DAYS = [0, 30, 90, 365] as const;

/** The hint of a stored token as shown in the list: "mcpu_ab12…". */
export function mcpTokenHint(hint: string): string {
  return hint ? `${hint}…` : "…";
}
