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

/** VS Code: .vscode/mcp.json. */
export function vscodeConfig(url: string, token?: string | null): string {
  return JSON.stringify(
    { servers: { [MCP_SERVER_NAME]: { type: "http", url, headers: { Authorization: mcpBearer(token) } } } },
    null,
    2,
  );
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
