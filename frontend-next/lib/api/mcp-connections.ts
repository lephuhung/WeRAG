/* MCP sign-in (OAuth): the consent page's calls and the person's connected
 * apps (/me/mcp-connections). A connected app acts as the person on /mcp
 * exactly like a personal token; disconnecting ends all of its tokens. */
import { apiDel, apiGet, apiPost } from "@/lib/api-client";
import type { AuthorizeOutcome, AuthorizeRequest } from "@/lib/oauth-authorize";

export interface MCPConnection {
  id: string;
  client_name: string;
  client_id: string;
  /** Organization the access is bound to; 0 for a Guest. */
  tenant_id: number;
  created_at: string;
  last_used_at: string | null;
  expires_at: string;
}

const ME = "/api/v1/me/mcp-connections";

export function listMyMCPConnections(): Promise<MCPConnection[]> {
  return apiGet<{ data?: MCPConnection[] }>(ME).then((r) => r.data ?? []);
}

export function revokeMyMCPConnection(id: string): Promise<void> {
  return apiDel(`${ME}/${encodeURIComponent(id)}`).then(() => undefined);
}

/** step: validate (before showing the page), approve or deny. */
export function authorizeStep(
  step: "validate" | "approve" | "deny",
  req: AuthorizeRequest,
): Promise<AuthorizeOutcome> {
  return apiPost<{ data: AuthorizeOutcome }>(`/api/v1/oauth/authorize/${step}`, req).then((r) => r.data);
}
