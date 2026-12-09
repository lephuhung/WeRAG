import { test } from "node:test";
import assert from "node:assert/strict";
import { deviceParts } from "./user-agent.ts";

test("common browsers and systems", () => {
  assert.deepEqual(
    deviceParts("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"),
    { browser: "Chrome", os: "Windows" },
  );
  assert.deepEqual(
    deviceParts("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0"),
    { browser: "Edge", os: "Windows" },
  );
  assert.deepEqual(
    deviceParts("Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1"),
    { browser: "Safari", os: "iPhone" },
  );
  assert.deepEqual(deviceParts("Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"), { browser: "Firefox", os: "Linux" });
  assert.deepEqual(
    deviceParts("Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) coc_coc_browser/130.0 Chrome/124.0 Mobile Safari/537.36"),
    { browser: "Cốc Cốc", os: "Android" },
  );
});

test("unknown parts are empty", () => {
  assert.deepEqual(deviceParts(""), { browser: "", os: "" });
  assert.deepEqual(deviceParts("Go-http-client/1.1"), { browser: "", os: "" });
});
