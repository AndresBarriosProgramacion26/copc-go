import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { convertV4MiniflareOptions, Log, LogLevel, Miniflare } from "miniflare";

// Route fault-injected keys through the same Worker entry point and use Miniflare's
// local R2 binding for ordinary reads of the checked-in COPC fixture.
const entry = `
import worker from "./worker.mjs";

let stalled = false;

export default {
  fetch(request, env, ctx) {
    if (new URL(request.url).pathname === "/stalled") {
      return Response.json(stalled);
    }
    const bucket = {
      get(key, options) {
        if (key === "stalled-get") {
          stalled = true;
          return new Promise(() => {});
        }
        if (key === "late-body") {
          return Promise.resolve({
            arrayBuffer() {
              const body = new Promise((_, reject) => {
                setTimeout(() => reject(new Error("late body failure")), 1500);
              });
              ctx.waitUntil(body.catch(() => {}));
              return body;
            },
          });
        }
        return env.COPC_BUCKET.get(key, options);
      },
    };
    return worker.fetch(request, { ...env, COPC_BUCKET: bucket }, ctx);
  },
};
`;

test("timed-out R2 reads release the Worker for the next COPC query", { timeout: 20000 }, async () => {
  const errors = [];
  class TestLog extends Log {
    logWithLevel(level, message) {
      if (level === LogLevel.ERROR) errors.push(message);
      super.logWithLevel(level, message);
    }
  }
  const mf = new Miniflare(convertV4MiniflareOptions({
    cf: false,
    compatibilityDate: "2026-10-01",
    modulesRoot: fileURLToPath(new URL(".", import.meta.url)),
    modules: [
      { type: "ESModule", path: "test-entry.mjs", contents: entry },
      { type: "ESModule", path: "worker.mjs", contents: await readFile(new URL("worker.mjs", import.meta.url)) },
      { type: "ESModule", path: "build/wasm_exec.js", contents: await readFile(new URL("build/wasm_exec.js", import.meta.url)) },
      { type: "CompiledWasm", path: "build/app.wasm", contents: await readFile(new URL("build/app.wasm", import.meta.url)) },
    ],
    r2Buckets: ["COPC_BUCKET"],
    bindings: { MAX_QUERY_MILLIS: "1000" },
    log: new TestLog(LogLevel.ERROR),
  }));
  try {
    const bucket = await mf.getR2Bucket("COPC_BUCKET");
    const fixture = await readFile(new URL("../../consistency/testdata/corpus/terrain_pf6.copc.laz", import.meta.url));
    await bucket.put("terrain", fixture);
    const query = (key) => mf.dispatchFetch(`http://localhost/query?key=${key}`);

    const checkHealthy = async (response) => {
      assert.equal(response.status, 200);
      assert.equal((await response.json()).points, 20000);
    };
    const checkTimeout = async (response) => {
      assert.equal(response.status, 504);
      assert.deepEqual(await response.json(), { error: "query deadline exceeded" });
    };

    // Warm the Go instance before timing the stalled and concurrent requests.
    await checkHealthy(await query("terrain"));
    const pending = query("stalled-get");
    while (!(await (await mf.dispatchFetch("http://localhost/stalled")).json())) {
      await new Promise((resolve) => setTimeout(resolve, 10));
    }
    const queued = query("terrain");
    await checkTimeout(await pending);
    await checkHealthy(await queued);

    await checkTimeout(await query("late-body"));
    await checkHealthy(await query("terrain"));
    // Let the injected body promise reject after the Worker has moved on.
    await new Promise((resolve) => setTimeout(resolve, 750));
    assert.deepEqual(errors, []);
  } finally {
    await mf.dispose();
  }
});
