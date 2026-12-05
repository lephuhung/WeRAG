// Copy control state: node --experimental-strip-types --test lib/copy-feedback.test.ts
import { describe, it } from "node:test";
import assert from "node:assert/strict";

import { copyReset, copyResult, copyStatusFor, initialCopyFeedback } from "./copy-feedback.ts";

describe("copy feedback", () => {
  it("starts idle", () => {
    assert.equal(copyStatusFor(initialCopyFeedback), "idle");
  });

  it("goes idle → copied → idle", () => {
    const s = copyResult(true, null, 1);
    assert.equal(copyStatusFor(s), "copied");
    assert.equal(copyStatusFor(copyReset(s, 1)), "idle");
  });

  it("goes idle → failed → idle", () => {
    const s = copyResult(false, null, 1);
    assert.equal(copyStatusFor(s), "failed");
    assert.equal(copyStatusFor(copyReset(s, 1)), "idle");
  });

  it("a second click owns the state: the first timer does not clear it", () => {
    let s = copyResult(true, null, 1);
    s = copyResult(false, null, 2);
    s = copyReset(s, 1);
    assert.equal(copyStatusFor(s), "failed");
    s = copyReset(s, 2);
    assert.equal(copyStatusFor(s), "idle");
  });

  it("shows the result only on the control it belongs to", () => {
    const s = copyResult(true, "b", 3);
    assert.equal(copyStatusFor(s, "b"), "copied");
    assert.equal(copyStatusFor(s, "a"), "idle");
    assert.equal(copyStatusFor(s), "idle");
  });
});
