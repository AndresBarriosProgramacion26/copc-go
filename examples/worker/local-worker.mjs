import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { convertV4MiniflareOptions, Miniflare } from "miniflare";

// Use only local simulated R2. An entry module can wrap the real Worker to
// inject faults without putting test hooks in the deployed code.
export async function localWorker({
  entry = 'export { default } from "./worker.mjs";',
  bindings = {},
  log,
} = {}) {
  const path = (name) => fileURLToPath(new URL(name, import.meta.url));
  return new Miniflare(convertV4MiniflareOptions({
    cf: false,
    compatibilityDate: "2026-10-01",
    modulesRoot: path("."),
    modules: [
      { type: "ESModule", path: path("test-entry.mjs"), contents: entry },
      { type: "ESModule", path: path("worker.mjs"), contents: await readFile(path("worker.mjs")) },
      { type: "ESModule", path: path("build/wasm_exec.js"), contents: await readFile(path("build/wasm_exec.js")) },
      { type: "CompiledWasm", path: path("build/app.wasm"), contents: await readFile(path("build/app.wasm")) },
    ],
    r2Buckets: ["COPC_BUCKET"],
    bindings,
    log,
  }));
}
