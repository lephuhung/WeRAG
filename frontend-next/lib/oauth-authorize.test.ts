// The MCP sign-in consent page's pure logic.
// Runs with: node --experimental-strip-types --test lib/oauth-authorize.test.ts
import { describe, it } from "node:test";
import assert from "node:assert/strict";

import {
  authorizeRequestFrom,
  displayHost,
  isNavigableRedirect,
  nextStep,
  originalQuery,
  resumePathFor,
} from "./oauth-authorize.ts";
import { resolveSafeNextPath } from "./safe-next.ts";

const QUERY =
  "response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Foauth%2Fmcp-oauth-client-metadata" +
  "&redirect_uri=http%3A%2F%2F127.0.0.1%3A33418%2Fcallback%3Fa%3D1%26b%3D2" +
  "&state=a%26b%20c&code_challenge=E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM&code_challenge_method=S256" +
  "&resource=https%3A%2F%2Fai.example%2Fmcp&scope=mcp%3Aread";

describe("authorizeRequestFrom", () => {
  it("reads every field, resource as a list", () => {
    const p = new URLSearchParams(QUERY + "&resource=https%3A%2F%2Fai.example%2Fmcp%2F");
    const req = authorizeRequestFrom(p);
    assert.equal(req.client_id, "https://claude.ai/oauth/mcp-oauth-client-metadata");
    assert.equal(req.redirect_uri, "http://127.0.0.1:33418/callback?a=1&b=2");
    assert.equal(req.state, "a&b c");
    assert.equal(req.code_challenge_method, "S256");
    assert.deepEqual(req.resource, ["https://ai.example/mcp", "https://ai.example/mcp/"]);
  });
  it("missing fields are empty, not undefined", () => {
    const req = authorizeRequestFrom(new URLSearchParams(""));
    assert.equal(req.client_id, "");
    assert.deepEqual(req.resource, []);
  });
});

describe("sign-in round trip", () => {
  it("survives the login page's next validation unchanged", () => {
    const resume = resumePathFor("?" + QUERY);
    assert.equal(resolveSafeNextPath(resume), resume);
    const back = new URL("https://x" + resolveSafeNextPath(resume)).searchParams;
    const req = authorizeRequestFrom(originalQuery(back));
    assert.equal(req.state, "a&b c");
    assert.equal(req.redirect_uri, "http://127.0.0.1:33418/callback?a=1&b=2");
    assert.deepEqual(req.resource, ["https://ai.example/mcp"]);
  });
  it("keeps non-ASCII state", () => {
    const back = new URL("https://x" + resumePathFor("state=ti%E1%BA%BFng")).searchParams;
    assert.equal(originalQuery(back).get("state"), "tiếng");
  });
  it("a direct query is used as it is", () => {
    const p = new URLSearchParams(QUERY);
    assert.equal(originalQuery(p), p);
  });
  it("a corrupt q falls back to the query itself", () => {
    const p = new URLSearchParams("q=%%%");
    assert.equal(originalQuery(p), p);
  });
  it("no query, no q", () => {
    assert.equal(resumePathFor(""), "/oauth/authorize");
  });
});

const AUTHZ = {
  client_id: "c",
  client_name: "Claude",
  redirect_uri: "https://claude.ai/cb",
  redirect_host: "claude.ai",
  localhost_redirect: false,
  scope: "mcp:read",
  resource: "https://ai.example/mcp",
};

describe("nextStep", () => {
  it("asks when valid", () => {
    assert.deepEqual(nextStep({ valid: true, authorization: AUTHZ }, "validate"), { kind: "ask" });
  });
  it("never navigates by itself at the validate step", () => {
    const o = { valid: false, error: "invalid_request", error_description: "PKCE required", redirect_to: "https://evil.example/cb?error=x" };
    assert.deepEqual(nextStep(o, "validate"), {
      kind: "back",
      to: "https://evil.example/cb?error=x",
      host: "evil.example",
      message: "PKCE required",
    });
  });
  it("navigates after the person clicked allow or refuse", () => {
    const o = { valid: true, redirect_to: "https://claude.ai/cb?code=1" };
    assert.deepEqual(nextStep(o, "approve"), { kind: "redirect", to: "https://claude.ai/cb?code=1" });
    const d = { valid: true, redirect_to: "https://claude.ai/cb?error=access_denied" };
    assert.equal(nextStep(d, "deny").kind, "redirect");
    const e = { valid: false, error: "invalid_request", redirect_to: "https://claude.ai/cb?error=x" };
    assert.equal(nextStep(e, "approve").kind, "redirect");
  });
  it("shows a fatal error", () => {
    assert.deepEqual(nextStep({ valid: false, error: "invalid_client", error_description: "unknown client" }, "validate"), {
      kind: "error",
      message: "unknown client",
    });
  });
  it("never navigates to a script scheme", () => {
    assert.equal(nextStep({ valid: false, redirect_to: "javascript:alert(1)" }, "approve").kind, "error");
    assert.equal(nextStep({ valid: false, redirect_to: "javascript:alert(1)" }, "validate").kind, "error");
    assert.equal(isNavigableRedirect("cursor://anysphere.cursor-retrieval/oauth/cb?code=1"), true);
    assert.equal(isNavigableRedirect("http://127.0.0.1:5000/cb"), true);
    assert.equal(isNavigableRedirect("data:text/html,x"), false);
    assert.equal(isNavigableRedirect("not a url"), false);
  });
});

describe("displayHost", () => {
  it("host for http(s), scheme + authority for an app", () => {
    assert.equal(displayHost("https://claude.ai/cb"), "claude.ai");
    assert.equal(displayHost("http://127.0.0.1:5000/cb"), "127.0.0.1:5000");
    assert.equal(displayHost("cursor://anysphere.cursor-retrieval/oauth/cb"), "cursor://anysphere.cursor-retrieval");
    assert.equal(displayHost("com.example.app:/oauth2redirect"), "com.example.app:");
  });
});
