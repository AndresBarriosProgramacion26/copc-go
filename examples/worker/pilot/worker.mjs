import worker from "../worker.mjs";
import { boundedBucket, cases, digest, key, size } from "./cases.mjs";

let isolate;
const used = new Set();
const hex = (bytes) => Array.from(new Uint8Array(bytes), (n) => n.toString(16).padStart(2, "0")).join("");
const json = (value, status = 200) => Response.json(value, { status });

export default {
  fetch(request, env, ctx) {
    const url = new URL(request.url);
    const [, route, prefix, id, extra] = url.pathname.split("/");
    if (route !== "pilot" || prefix !== env.PILOT_PREFIX || extra !== undefined || url.search ||
        !/^[a-z0-9-]+$/.test(prefix ?? "") || !env.PILOT_TOKENS ||
        !Number.isFinite(Number(env.PILOT_END_MS)) || Date.now() >= Number(env.PILOT_END_MS)) {
      return json({ error: "not found" }, 404);
    }
    const tokens = JSON.parse(env.PILOT_TOKENS);
    if (!Object.hasOwn(tokens, id) || request.headers.get("authorization") !== `Bearer ${tokens[id]}` ||
        used.has(id) || request.method !== (id === "upload" ? "PUT" : "GET") ||
        (id !== "upload" && !Object.hasOwn(cases, id))) {
      return json({ error: "not found" }, 404);
    }
    used.add(id);
    isolate ??= crypto.randomUUID();
    const started = Date.now();
    const objectKey = key(prefix);

    async function run() {
      if (id === "upload") {
        if (request.headers.get("content-length") !== String(size) || !request.body) {
          return json({ error: "invalid upload size" }, 400);
        }
        // One fixed-length, checksummed put; no multipart upload and no retries.
        const object = await env.COPC_BUCKET.put(objectKey, request.body, {
          sha256: digest,
          onlyIf: new Headers({ "if-none-match": "*" }),
          storageClass: "Standard",
        });
        if (object === null || object.size !== size || !object.checksums.sha256 ||
            hex(object.checksums.sha256) !== digest) {
          return json({ error: "upload verification failed" }, 400);
        }
        return json({ size: object.size, sha256: hex(object.checksums.sha256), writes: 1 });
      }

      const budget = boundedBucket(env.COPC_BUCKET, objectKey, cases[id], { stall: id === "cancel", deadline: Number(env.PILOT_END_MS) });
      console.log(JSON.stringify({ pilot: id, isolate, stage: "started" }));
      let response;
      if (id === "eof") {
        const obj = await budget.binding.get(objectKey, { range: { offset: size - 1, length: 2 } });
        response = obj ? json({ hex: hex(await obj.arrayBuffer()) }) : json({ error: "missing" }, 404);
      } else {
        const query = new URL("https://pilot.invalid/query");
        query.searchParams.set("key", objectKey);
        const { width } = cases[id];
        if (width !== undefined) {
          query.searchParams.set("minx", "637000");
          query.searchParams.set("miny", "851000");
          query.searchParams.set("maxx", String(637000 + width));
          query.searchParams.set("maxy", String(851000 + width));
          query.searchParams.set("resolution", "1");
        }
        response = await worker.fetch(new Request(query), {
          COPC_BUCKET: budget.binding,
          ...(id === "cancel" ? { MAX_QUERY_MILLIS: "3000" } : {}),
        }, ctx);
      }
      const answer = await response.json();
      const measurement = {
        pilot: id, isolate, status: response.status, wall_ms: Date.now() - started,
        ...budget.counts, answer,
      };
      console.log(JSON.stringify({ stage: "finished", ...measurement }));
      return json(measurement, response.status);
    }

    const result = run().catch((error) => {
      // Only fixed case IDs reach here. Never log headers or the secret.
      console.log(JSON.stringify({ pilot: id, isolate, stage: "failed", error: String(error.message) }));
      return json({ error: "pilot case failed" }, 500);
    });
    ctx.waitUntil(result);
    return result;
  },
};
