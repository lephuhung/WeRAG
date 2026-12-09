/* Personal MCP tokens (/me/mcp-tokens): an outside AI agent connects to
 * /mcp with one and acts as the person, read-only. The token itself is
 * returned once, by create; lists carry only its hint. The organization
 * switch (/tenant/mcp-access, Admin) decides whether members' tokens also
 * reach the organization's knowledge bases. */
import { apiDel, apiGet, apiPost, apiPut } from "@/lib/api-client";

export interface MCPUserToken {
  id: string;
  name: string;
  /** Organization the token is bound to; 0 for a Guest. */
  tenant_id: number;
  /** First characters of the token ("mcpu_ab12…"). */
  token_hint: string;
  last_used_at: string | null;
  expires_at: string | null;
  expired: boolean;
  created_at: string;
  /** Where the token connects ("/mcp"). */
  path: string;
}

/** Create's answer: the only time the token itself is sent. */
export interface MCPUserTokenCreated extends MCPUserToken {
  token: string;
}

/** Most live tokens a person may hold (types.MaxLiveMCPUserTokens). */
export const MAX_LIVE_MCP_TOKENS = 5;

const ME = "/api/v1/me/mcp-tokens";

export function listMyMCPTokens(): Promise<MCPUserToken[]> {
  return apiGet<{ data?: MCPUserToken[] }>(ME).then((r) => r.data ?? []);
}

/** expiresInDays 0 = no expiry. */
export function createMyMCPToken(name: string, expiresInDays: number): Promise<MCPUserTokenCreated> {
  return apiPost<{ data: MCPUserTokenCreated }>(ME, { name, expires_in_days: expiresInDays }).then((r) => r.data);
}

export function revokeMyMCPToken(id: string): Promise<void> {
  return apiDel(`${ME}/${encodeURIComponent(id)}`).then(() => undefined);
}

const ACCESS = "/api/v1/tenant/mcp-access";

/** Admin only. Members read the state from the organization object
 * (mcp_member_kb_access in /auth/me). */
export function getOrgMCPAccess(): Promise<boolean> {
  return apiGet<{ data?: { member_kb_access?: boolean } }>(ACCESS).then((r) => r.data?.member_kb_access === true);
}

export function setOrgMCPAccess(memberKBAccess: boolean): Promise<boolean> {
  return apiPut<{ data?: { member_kb_access?: boolean } }>(ACCESS, { member_kb_access: memberKBAccess }).then(
    (r) => r.data?.member_kb_access === true,
  );
}
