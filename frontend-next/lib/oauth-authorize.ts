/* The consent page of MCP sign-in (/oauth/authorize): reading the OAuth
 * authorization request from the query, and carrying it through the
 * sign-in round trip. Pure, so it runs under
 * `node --experimental-strip-types --test lib/oauth-authorize.test.ts`. */

export const OAUTH_AUTHORIZE_PATH = "/oauth/authorize";

/** The authorization request as the backend validates it
 * (types.MCPConnectAuthorizeRequest). */
export interface AuthorizeRequest {
  response_type: string;
  client_id: string;
  redirect_uri: string;
  state: string;
  scope: string;
  code_challenge: string;
  code_challenge_method: string;
  resource: string[];
}

const FIELDS = [
  "response_type",
  "client_id",
  "redirect_uri",
  "state",
  "scope",
  "code_challenge",
  "code_challenge_method",
] as const;

/** The request carried by the query string; `resource` may repeat. */
export function authorizeRequestFrom(params: URLSearchParams): AuthorizeRequest {
  const req = { resource: params.getAll("resource") } as AuthorizeRequest;
  for (const f of FIELDS) req[f] = params.get(f) ?? "";
  return req;
}

function toBase64Url(s: string): string {
  const bytes = new TextEncoder().encode(s);
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function fromBase64Url(s: string): string | null {
  if (!/^[A-Za-z0-9_-]*$/.test(s)) return null;
  try {
    const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/"));
    const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0));
    return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    return null;
  }
}

/* The login page validates ?next= by percent-decoding it (safe-next.ts),
 * which would mangle the request's own encoded values (a state with %26, a
 * redirect URI with a query). So the whole query travels as one base64url
 * parameter `q`, which no decoding changes. */

/** The page to return to after signing in, for this query string. */
export function resumePathFor(search: string): string {
  const query = search.startsWith("?") ? search.slice(1) : search;
  return query ? `${OAUTH_AUTHORIZE_PATH}?q=${toBase64Url(query)}` : OAUTH_AUTHORIZE_PATH;
}

/** The query this page was opened with, unwrapping `q` after sign-in. */
export function originalQuery(params: URLSearchParams): URLSearchParams {
  const packed = params.get("q");
  if (packed !== null && !params.has("client_id")) {
    const query = fromBase64Url(packed);
    if (query !== null) return new URLSearchParams(query);
  }
  return params;
}

/** Answer of POST /oauth/authorize/{validate,approve,deny}. */
export interface AuthorizeOutcome {
  valid: boolean;
  error?: string;
  error_description?: string;
  /** Where the browser goes next: the client's redirect URI. */
  redirect_to?: string;
  authorization?: {
    client_id: string;
    client_name: string;
    client_id_host?: string;
    redirect_uri: string;
    redirect_host: string;
    localhost_redirect: boolean;
    scope: string;
    resource: string;
  };
  /** The organization the access is bound to; null for a Guest. */
  organization?: { id: number; name: string } | null;
}

/** What the page does with an outcome. */
export type AuthorizeStep =
  | { kind: "ask" }
  | { kind: "redirect"; to: string }
  | { kind: "back"; to: string; host: string; message: string }
  | { kind: "error"; message: string };

/** Which call produced the outcome. */
export type AuthorizeCall = "validate" | "approve" | "deny";

/* Only an answer the person clicked navigates by itself. A validate error
 * that the backend would send back to the client is shown with a button:
 * registration is open to anyone, so navigating on page load would make
 * this page an open redirector (RFC 9700 §4.11). */
export function nextStep(o: AuthorizeOutcome, call: AuthorizeCall): AuthorizeStep {
  const message = o.error_description || o.error || "";
  if (o.redirect_to && isNavigableRedirect(o.redirect_to)) {
    if (call !== "validate") return { kind: "redirect", to: o.redirect_to };
    if (!o.valid) return { kind: "back", to: o.redirect_to, host: displayHost(o.redirect_to), message };
  }
  if (o.valid && o.authorization) return { kind: "ask" };
  return { kind: "error", message };
}

/** Where a redirect goes, as the page shows it: the host for http(s),
 * scheme + authority for an app scheme (mirrors the backend's redirectHost). */
export function displayHost(to: string): string {
  try {
    const u = new URL(to);
    if (u.protocol === "http:" || u.protocol === "https:") return u.host;
    return u.host ? `${u.protocol}//${u.host}` : u.protocol;
  } catch {
    return "";
  }
}

/* Defence in depth: the backend only returns registered redirect URIs, but
 * the page still never navigates to a scheme that runs in this origin. */
const BLOCKED_SCHEMES = new Set(["javascript:", "data:", "vbscript:", "file:", "about:", "blob:"]);

export function isNavigableRedirect(to: string): boolean {
  try {
    const u = new URL(to);
    return !BLOCKED_SCHEMES.has(u.protocol);
  } catch {
    return false;
  }
}
