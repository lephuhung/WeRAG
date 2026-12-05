// Connection snippets and package status of the "Connect an agent (MCP)" page.
// Runs with: node --experimental-strip-types --test lib/mcp-connect.test.ts
import { describe, it } from "node:test";
import assert from "node:assert/strict";

import {
  claudeCodeCommand,
  claudeCodeSignInCommand,
  cursorConfig,
  mcpBearer,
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

  it("shows a stored token by its hint", () => {
    assert.equal(mcpTokenHint("mcpu_ab12"), "mcpu_ab12…");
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
