import { OAuthAuthorizePage } from "@/components/auth/oauth-authorize";

/* Authorization endpoint of MCP sign-in (OAuth 2.1): the person allows or
 * refuses an MCP client acting as them on /mcp. */
export default function OAuthAuthorizeRoute() {
  return <OAuthAuthorizePage />;
}
