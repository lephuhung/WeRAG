/* Runs with: node --experimental-strip-types --test lib/api/personal-space.test.ts */
import { beforeEach, describe, it } from "node:test";
import assert from "node:assert/strict";

const store = new Map<string, string>();
(globalThis as unknown as { localStorage: Storage }).localStorage = {
  getItem: (k: string) => store.get(k) ?? null,
  setItem: (k: string, v: string) => void store.set(k, String(v)),
  removeItem: (k: string) => void store.delete(k),
  clear: () => store.clear(),
  key: () => null,
  length: 0,
} as Storage;

const { authHeaders, isPersonalSpaceSelected, setPathTenant, setPersonalSpaceSelected, storedScopeHeaders } = await import(
  "../api-client.ts"
);

describe("personal space headers", () => {
  beforeEach(() => {
    store.clear();
    store.set("weknora_selected_tenant_id", "7");
  });

  it("sends the organization until Cá nhân is selected", () => {
    assert.deepEqual(storedScopeHeaders(), { "X-Tenant-ID": "7" });
    setPersonalSpaceSelected(true);
    assert.equal(isPersonalSpaceSelected(), true);
    assert.deepEqual(storedScopeHeaders(), { "X-Personal-Space": "1" });
    assert.equal(authHeaders()["X-Tenant-ID"], undefined);
    assert.equal(authHeaders()["X-Personal-Space"], "1");
  });

  it("keeps the organization for the session's own /auth/me and a named path", () => {
    setPersonalSpaceSelected(true);
    assert.deepEqual(storedScopeHeaders(true), { "X-Tenant-ID": "7" });
    setPathTenant("/api/v1/sessions/hidden", 10000);
    assert.equal(authHeaders("/api/v1/sessions/hidden/documents")["X-Tenant-ID"], "10000");
    assert.equal(authHeaders("/api/v1/sessions/hidden/documents")["X-Personal-Space"], undefined);
    setPathTenant("/api/v1/sessions/hidden", null);
  });

  it("leaving Cá nhân restores the stored organization", () => {
    setPersonalSpaceSelected(true);
    setPersonalSpaceSelected(false);
    assert.deepEqual(storedScopeHeaders(), { "X-Tenant-ID": "7" });
  });
});
