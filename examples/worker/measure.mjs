// Local rehearsal of the README's Autzen query workload.
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile, stat } from "node:fs/promises";
import { localWorker } from "./local-worker.mjs";

const path = process.argv[2];
if (!path || process.argv.length !== 3) {
  throw new Error("usage: npm run measure -- /path/to/autzen-classified.copc.laz");
}
assert.equal((await stat(path)).size, 81_123_042, "unexpected Autzen file size");
const fixture = await readFile(path);
const sha = createHash("sha256").update(fixture).digest("hex");
assert.equal(
  sha,
  "db2d56cdfa058bffccdc5d6019dae2fc9c6a551df10a5523c06c76a3e25a27fa",
  "expected the public Autzen COPC fixture linked in README.md",
);
const key = "autzen.copc.laz";
const mf = await localWorker();

try {
  const bucket = await mf.getR2Bucket("COPC_BUCKET");
  await bucket.put(key, fixture);
  console.log(JSON.stringify({ fixture_bytes: fixture.length, sha256: sha }));

  async function query(name, width, start = performance.now()) {
    const q = new URLSearchParams({ key });
    if (width !== undefined) {
      q.set("minx", "637000");
      q.set("miny", "851000");
      q.set("maxx", String(637000 + width));
      q.set("maxy", String(851000 + width));
      q.set("resolution", "1");
    }
    const response = await mf.dispatchFetch(`http://localhost/query?${q}`);
    const body = await response.json();
    console.log(JSON.stringify({
      name,
      status: response.status,
      wall_ms: Math.round(performance.now() - start),
      ...body,
    }));
    return { status: response.status, body };
  }

  const normal = await query("1000 ft", 1000);
  assert.equal(normal.status, 200);
  assert.equal(normal.body.points, 659424);
  const larger = await query("1250 ft", 1250);
  assert.equal(larger.status, 200);
  assert.equal(larger.body.points, 1008704);
  for (const width of [1500, 2000]) {
    const refused = await query(`${width} ft`, width);
    assert.equal(refused.status, 400);
    assert.match(refused.body.error, /more than the limit of 33554432 bytes/);
  }
  const whole = await query("whole file");
  assert.equal(whole.status, 400);
  assert.match(whole.body.error, /more than the limit of 5000000/);

  const start = performance.now();
  const concurrent = await Promise.all(
    Array.from({ length: 6 }, (_, i) => query(`concurrent ${i + 1}`, 1000, start)),
  );
  for (const result of concurrent) {
    assert.equal(result.status, 200);
    assert.equal(result.body.points, normal.body.points);
  }

  // A range past EOF is relevant to EVLR and LAZ readers. Ordinary COPC
  // queries don't issue it, so check the simulated binding directly.
  const last = await bucket.get(key, {
    range: { offset: fixture.length - 1, length: 2 },
  });
  assert(last);
  const bytes = new Uint8Array(await last.arrayBuffer());
  assert.deepEqual(bytes, new Uint8Array(fixture.subarray(-1)));
  console.log(JSON.stringify({ name: "range past EOF", bytes: bytes.length }));
} finally {
  await mf.dispose();
}
