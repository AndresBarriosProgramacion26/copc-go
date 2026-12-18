import assert from "node:assert/strict";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { convertV4MiniflareOptions, Miniflare } from "miniflare";
import { boundedBucket, limits, size } from "./cases.mjs";
import { prepare, runMatrix } from "./run.mjs";

// Prove budget exhaustion and malformed/unbounded requests are rejected
// before the binding is invoked.
let calls = 0;
const fake = { async get() { calls++; return { size, range: { length: 2 }, arrayBuffer: async () => new ArrayBuffer(2) }; } };
const bound = boundedBucket(fake, "fixed", { calls: 1, bytes: 2 });
await assert.rejects(bound.binding.get("other", { range: { length: 2 } }));
await assert.rejects(bound.binding.get("fixed", {}));
await assert.rejects(bound.binding.get("fixed", { range: { offset: -1, length: 2 } }));
await assert.rejects(bound.binding.get("fixed", { range: { suffix: 0 } }));
assert.equal(calls, 0);
const body = await bound.binding.get("fixed", { range: { offset: size - 1, length: 2 } });
await body.arrayBuffer();
await assert.rejects(body.arrayBuffer());
await assert.rejects(bound.binding.get("fixed", { range: { length: 1 } }));
assert.equal(calls, 1);
assert.deepEqual(bound.counts, { reads: 1, reserved: 2, fetched: 2, backendBodies: 1 });
const expired = boundedBucket(fake, "fixed", { calls: 1, bytes: 2 }, { deadline: 1 });
await assert.rejects(expired.binding.get("fixed", { range: { length: 1 } }));
assert.equal(calls, 1);
console.log(JSON.stringify(limits));

const [fixture, temp] = process.argv.slice(2);
assert(fixture && temp);
const dir = await mkdtemp(join(temp, "pilot-local-"));
const statePath = join(dir, "state.json");
const secretsPath = join(dir, "secrets.json");
const prefix = await prepare(statePath, secretsPath, fixture);
const deadline = Date.now() + 5 * 60 * 1000;
const root = fileURLToPath(new URL("../", import.meta.url));
const module = async (type, name) => ({ type, path: join(root, name), contents: await readFile(join(root, name)) });
const mf = new Miniflare(convertV4MiniflareOptions({
  cf: false,
  compatibilityDate: "2026-10-01",
  modulesRoot: root,
  modules: [
    await module("ESModule", "pilot/worker.mjs"),
    await module("ESModule", "pilot/cases.mjs"),
    await module("ESModule", "worker.mjs"),
    await module("ESModule", "build/wasm_exec.js"),
    await module("CompiledWasm", "build/app.wasm"),
  ],
  r2Buckets: ["COPC_BUCKET"],
  bindings: {
    PILOT_PREFIX: prefix,
    PILOT_END_MS: String(deadline),
    ...JSON.parse(await readFile(secretsPath, "utf8")),
  },
}));
try {
  const denied = await mf.dispatchFetch(`http://localhost/pilot/${prefix}/normal`);
  assert.equal(denied.status, 404);
  await runMatrix(statePath, String(await mf.ready), fixture, deadline, join(dir, "results.jsonl"), true);
} finally {
  await mf.dispose();
  await rm(dir, { recursive: true, force: true });
}
