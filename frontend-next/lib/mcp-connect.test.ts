// Connection snippets and package status of the "Connect an agent (MCP)" page.
// Runs with: node --experimental-strip-types --test lib/mcp-connect.test.ts
import { describe, it } from "node:test";
import assert from "node:assert/strict";

import {
  MCP_PERSONAL_TOOLS,
  agentConnectPrompt,
  antigravityConfig,
  antigravitySignInConfig,
  claudeCodeCommand,
  claudeCodeSignInCommand,
  cursorConfig,
  mcpBearer,
  mcpCheckCommand,
  mcpEndpointURL,
  mcpPackageStatus,
  mcpTokenHint,
  vscodeConfig,
} from "./mcp-connect.ts";
import type { UsageEntitlement, UsageSummary } from "./api/usage.ts";

const URL = "https://ai.example.vn/mcp";

describe("snippets", () => {
  it("builds the address from the origin", () => {
    assert.equal(mcpEndpointURL("https://ai.example.vn"), URL);
    assert.equal(mcpEndpointURL("https://ai.example.vn/"), URL);
  });

  it("uses a placeholder until a token exists", () => {
    assert.equal(mcpBearer(""), "Bearer <token>");
    assert.equal(mcpBearer(null), "Bearer <token>");
    assert.equal(mcpBearer("mcpu_x"), "Bearer mcpu_x");
  });

  it("writes the Claude Code command", () => {
    assert.equal(
      claudeCodeCommand(URL, "mcpu_abc"),
      'claude mcp add --transport http werag https://ai.example.vn/mcp --header "Authorization: Bearer mcpu_abc"',
    );
  });

  it("writes each client's current JSON schema", () => {
    assert.deepEqual(JSON.parse(cursorConfig(URL, "mcpu_abc")), {
      mcpServers: { werag: { url: URL, headers: { Authorization: "Bearer mcpu_abc" } } },
    });
    assert.deepEqual(JSON.parse(vscodeConfig(URL)), {
      servers: { werag: { type: "http", url: URL, headers: { Authorization: "Bearer <token>" } } },
    });
  });

  it("writes Antigravity's serverUrl, never url", () => {
    const withToken = antigravityConfig(URL, "mcpu_abc");
    assert.deepEqual(JSON.parse(withToken), {
      mcpServers: { werag: { serverUrl: URL, headers: { Authorization: "Bearer mcpu_abc" } } },
    });
    assert.ok(!withToken.includes('"url"'));
    const signIn = antigravitySignInConfig(URL);
    assert.deepEqual(JSON.parse(signIn), { mcpServers: { werag: { serverUrl: URL } } });
    assert.ok(!signIn.includes("headers"));
    assert.ok(!signIn.includes("Bearer"));
    assert.ok(!signIn.includes('"url"'));
  });

  it("shows a stored token by its hint", () => {
    assert.equal(mcpTokenHint("mcpu_ab12"), "mcpu_ab12…");
  });
});

describe("agent message", () => {
  const RULES = "When you need information from WeRAG:\n- Start with list_knowledge_bases.";
  const TOKEN = "mcpu_test_0123456789";
  const commands = (token?: string | null) => [
    claudeCodeCommand(URL, token),
    cursorConfig(URL, token),
    antigravityConfig(URL, token),
    vscodeConfig(URL, token),
    mcpCheckCommand(URL, token),
  ];

  it("lists the eight personal tools", () => {
    assert.equal(MCP_PERSONAL_TOOLS.length, 8);
  });

  for (const locale of ["en", "vi"] as const) {
    it(`carries the token, the client snippets and the checks (${locale})`, () => {
      const p = agentConnectPrompt({ url: URL, token: TOKEN, locale, rules: RULES });
      assert.ok(p.includes(URL));
      assert.ok(p.includes(`Authorization: Bearer ${TOKEN}`));
      assert.ok(p.includes("Streamable HTTP"));
      for (const c of commands(TOKEN)) assert.ok(p.includes(c), c);
      for (const name of MCP_PERSONAL_TOOLS) assert.ok(p.includes(name), name);
      assert.ok(p.includes(MCP_PERSONAL_TOOLS.join(", ")));
      assert.ok(p.includes(`'{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`));
      assert.ok(p.includes("-H 'Accept: application/json, text/event-stream'"));
      assert.ok(p.includes(RULES));
      assert.ok(!p.includes("<token>"));
    });

    it(`keeps the placeholder without a token (${locale})`, () => {
      for (const token of [null, undefined, ""]) {
        const p = agentConnectPrompt({ url: URL, token, locale, rules: RULES });
        assert.ok(p.includes("Bearer <token>"));
        for (const c of commands(token)) assert.ok(p.includes(c), c);
        assert.ok(!/Bearer (undefined|null)\b/.test(p));
      }
    });
  }

  it("writes the same commands in both locales", () => {
    const fences = (p: string) => p.match(/```[a-z]*\n[\s\S]*?\n```/g) ?? [];
    for (const token of [TOKEN, null]) {
      const en = fences(agentConnectPrompt({ url: URL, token, locale: "en", rules: RULES }));
      const vi = fences(agentConnectPrompt({ url: URL, token, locale: "vi", rules: RULES }));
      assert.equal(en.length, 5);
      assert.deepEqual(vi, en);
    }
  });
});

function ent(over: Partial<UsageEntitlement> = {}): UsageEntitlement {
  return {
    source: "user", subscription_id: "s", plan_id: "p", plan_code: "c", plan_name: "Gói", mode: "pool",
    has_seat: true, counted_scope: "user", expired: false, limits: [], features: {}, ...over,
  };
}

function summary(e: UsageEntitlement | null, todayCharged = 0, over: Partial<UsageSummary> = {}): UsageSummary {
  const totals = (charged: number, calls: number) => ({
    period_key: "", questions: 0, tokens: 0, prompt_tokens: 0, completion_tokens: 0,
    mcp_charged_tokens: charged, mcp_calls: calls,
  });
  return {
    timezone: "Asia/Ho_Chi_Minh", enforced: true, entitlement: e, mcp_token_multiplier: 3,
    user: { scope_type: "user", scope_id: "u", today: totals(todayCharged, 2), month: totals(todayCharged + 500, 9) },
    ...over,
  };
}

describe("mcpPackageStatus", () => {
  it("reads a package with a daily cap", () => {
    const s = mcpPackageStatus(summary(ent({ features: { "mcp.daily_tokens": 1000 } }), 400));
    assert.equal(s.reason, "ok");
    assert.equal(s.refused, false);
    assert.equal(s.multiplier, 3);
    assert.equal(s.dailyCap, 1000);
    assert.equal(s.leftToday, 600);
    assert.deepEqual(s.today, { calls: 2, charged: 400 });
    assert.deepEqual(s.month, { calls: 9, charged: 900 });
  });

  it("has no left-today without a cap", () => {
    assert.equal(mcpPackageStatus(summary(ent())).leftToday, null);
  });

  it("refuses in the backend's order", () => {
    assert.equal(mcpPackageStatus(summary(null)).reason, "noPackage");
    assert.equal(mcpPackageStatus(summary(ent({ expired: true, features: {} }))).reason, "expired");
    assert.equal(mcpPackageStatus(summary(ent({ mode: "seat", has_seat: false }))).reason, "noSeat");
    const exhausted = ent({
      limits: [{ metric: "tokens", period: "month", limit: 10, period_key: "", used: 10, remaining: 0, exhausted: true }],
    });
    assert.equal(mcpPackageStatus(summary(exhausted)).reason, "limitReached");
    const capped = mcpPackageStatus(summary(ent({ features: { "mcp.daily_tokens": 1000 } }), 1000));
    assert.equal(capped.reason, "dailyCapReached");
    assert.equal(capped.leftToday, 0);
    assert.equal(capped.refused, true);
  });

  it("allows any package: no MCP feature needed, no daily cap when unset", () => {
    for (const features of [{}, { "session.max_turns": 20 }, { "mcp.daily_tokens": 0 }]) {
      const s = mcpPackageStatus(summary(ent({ features }), 10_000_000));
      assert.equal(s.reason, "ok");
      assert.equal(s.refused, false);
      assert.equal(s.dailyCap, 0);
    }
  });

  it("refuses nothing while enforcement is off", () => {
    const s = mcpPackageStatus(summary(null, 0, { enforced: false }));
    assert.equal(s.reason, "noPackage");
    assert.equal(s.refused, false);
  });

  it("falls back to the default multiplier", () => {
    assert.equal(mcpPackageStatus(summary(ent(), 0, { mcp_token_multiplier: undefined })).multiplier, 2);
    assert.equal(mcpPackageStatus(null).reason, "noPackage");
  });
});

describe("claudeCodeSignInCommand", () => {
  it("carries no token or header", () => {
    assert.equal(
      claudeCodeSignInCommand("https://ai.example/mcp"),
      "claude mcp add --transport http werag https://ai.example/mcp",
    );
  });
});
