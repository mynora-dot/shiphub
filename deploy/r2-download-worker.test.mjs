import assert from "node:assert/strict";
import { test } from "node:test";
import worker from "./r2-download-worker.js";

test("delivery preserves the signed origin URI, range, and response", async (t) => {
  const env = {
    R2_BUCKET: "shiphub-assets",
    R2_API_ORIGIN: "https://account.r2.cloudflarestorage.com",
  };
  const oldFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = oldFetch; });
  let forwarded = 0;
  globalThis.fetch = async (url, options) => {
    forwarded++;
    assert.equal(url.href, env.R2_API_ORIGIN +
      "/shiphub-assets/prefix/test%20file.zip?X-Amz-Signature=dummy&response-content-disposition=attachment%3B%20filename%3Dtest.zip");
    assert.equal(options.headers.get("Range"), "bytes=0-2");
    assert.equal(options.headers.get("Cookie"), null);
    assert.equal(options.redirect, "manual");
    return new Response("abc", { status: 206, headers: { "Content-Range": "bytes 0-2/7" } });
  };

  const host = "https://download.example.com";
  const response = await worker.fetch(new Request(host +
    "/shiphub-assets/prefix/test%20file.zip?X-Amz-Signature=dummy&response-content-disposition=attachment%3B%20filename%3Dtest.zip", {
    headers: { Range: "bytes=0-2", Cookie: "cookie=ignored" },
  }), env);
  assert.equal(response.status, 206);
  assert.equal(response.headers.get("Content-Range"), "bytes 0-2/7");
  assert.equal(response.headers.get("Cache-Control"), "private, no-store");
  assert.equal(await response.text(), "abc");
  for (const path of ["/other-bucket/test?X-Amz-Signature=dummy", "/shiphub-assets/test"]) {
    assert.equal((await worker.fetch(new Request(host + path), env)).status, 403);
  }
  assert.equal(forwarded, 1);
});
