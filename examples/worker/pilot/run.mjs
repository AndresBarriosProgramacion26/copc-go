import assert from "node:assert/strict";
import { randomBytes, createHash } from "node:crypto";
import { createReadStream, openSync, closeSync, readSync, readFileSync, statSync, writeFileSync, appendFileSync } from "node:fs";
import { request as httpRequest } from "node:http";
import { request as httpsRequest } from "node:https";
import { fileURLToPath } from "node:url";
import { authorization, cases, digest, ids, limits, size } from "./cases.mjs";

const readState = (path) => JSON.parse(readFileSync(path, "utf8"));
function saveState(path, state, flag = "w") {
  writeFileSync(path, JSON.stringify(state), { flag, mode: 0o600 });
}

async function verifyFixture(path) {
  assert.equal(statSync(path).size, size);
  const hash = createHash("sha256");
  for await (const chunk of createReadStream(path)) hash.update(chunk);
  assert.equal(hash.digest("hex"), digest);
}

export async function prepare(statePath, secretsPath, fixture) {
  assert(limits.invocations <= 16 && limits.reads <= 1024 && limits.fetchedBytes <= 256 * 1024 * 1024);
  await verifyFixture(fixture);
  const state = {
    prefix: `copc-pilot-${randomBytes(8).toString("hex")}`,
    tokens: Object.fromEntries(ids.map((id) => [id, randomBytes(32).toString("hex")])),
    attempts: [],
  };
  saveState(statePath, state, "wx");
  writeFileSync(secretsPath, JSON.stringify({ PILOT_TOKENS: JSON.stringify(state.tokens) }), { flag: "wx", mode: 0o600 });
  return state.prefix;
}

export async function runMatrix(statePath, base, fixture, deadline, resultsPath, local = false) {
  await verifyFixture(fixture);
  closeSync(openSync(statePath + ".started", "wx", 0o600));
  const state = readState(statePath);
  assert.equal(state.attempts.length, 0, "the one-shot runner has already started");
  assert(Number.isSafeInteger(deadline) && deadline > Date.now() && deadline <= Date.now() + 20 * 60 * 1000);
  const origin = new URL(base);
  if (local) {
    assert(origin.protocol === "http:" && ["127.0.0.1", "localhost"].includes(origin.hostname));
  } else {
    assert(origin.protocol === "https:" && origin.hostname.startsWith(authorization.worker + ".") &&
      origin.hostname.endsWith(".workers.dev") && !origin.port);
  }
  assert(!origin.username && !origin.password && !origin.search && origin.pathname === "/");
  const request = local ? httpRequest : httpsRequest;
  writeFileSync(resultsPath, "", { flag: "wx", mode: 0o600 });

  function record(value) {
    appendFileSync(resultsPath, JSON.stringify(value) + "\n", { mode: 0o600 });
    console.log(JSON.stringify(value));
  }

  // Persist the attempt before sending anything. No retry, redirect, or
  // automatic re-execution is allowed. Each case has its own credential.
  function invoke(id) {
    assert(Object.hasOwn(state.tokens, id) && !state.attempts.includes(id));
    assert(state.attempts.length < limits.invocations && Date.now() < deadline);
    state.attempts.push(id);
    saveState(statePath, state);
    const started = Date.now();
    const controller = new AbortController();
    const cancel = id === "cancel";
    const upload = id === "upload";
    const timer = setTimeout(() => {
      controller.abort();
    }, Math.min(deadline - started, cancel ? 1200 : upload ? 120000 : 60000));
    return new Promise((resolve, reject) => {
      const req = request(new URL(`/pilot/${state.prefix}/${id}`, origin), {
        method: upload ? "PUT" : "GET",
        headers: {
          authorization: `Bearer ${state.tokens[id]}`,
          ...(upload ? { "content-length": String(size), "content-type": "application/octet-stream" } : {}),
        },
        signal: controller.signal,
        agent: false,
      }, (res) => {
        let data = "";
        res.setEncoding("utf8");
        res.on("data", (s) => {
          data += s;
          if (data.length > 64 * 1024) req.destroy(new Error("response too large"));
        });
        res.on("end", () => {
          clearTimeout(timer);
          try {
            const val = { id, status: res.statusCode, elapsed_ms: Date.now() - started, body: JSON.parse(data) };
            record(val);
            resolve(val);
          } catch (error) { reject(error); }
        });
        res.on("error", reject);
      });
      req.on("error", (error) => {
        clearTimeout(timer);
        if (cancel && controller.signal.aborted && Date.now() < deadline) {
          const val = { id, client_cancelled: true, elapsed_ms: Date.now() - started };
          record(val);
          resolve(val);
        } else {
          record({ id, error: String(error.message) });
          reject(error);
        }
      });
      if (upload) {
        const stream = createReadStream(fixture);
        stream.on("error", (error) => req.destroy(error));
        req.on("close", () => stream.destroy());
        stream.pipe(req);
      } else {
        req.end();
      }
    });
  }

  const uploaded = await invoke("upload");
  assert.equal(uploaded.status, 200);
  assert.deepEqual(uploaded.body, { size, sha256: digest, writes: 1 });
  const check = ({ id, status, body }) => {
    const plan = cases[id];
    assert(body.reads <= plan.calls && body.reserved <= plan.bytes && body.fetched <= body.reserved);
    if (plan.points) {
      assert.equal(status, 200);
      assert.equal(body.answer.points, plan.points);
    } else {
      assert.equal(status, 400);
      assert(body.answer.error.includes(plan.error));
    }
  };
  for (const id of ["normal", "large", "refuse1500", "refuse2000", "whole"]) check(await invoke(id));
  const concurrent = await Promise.allSettled(Array.from({ length: 6 }, (_, i) => invoke(`concurrent${i + 1}`)));
  for (const result of concurrent) {
    if (result.status === "rejected") throw result.reason;
    check(result.value);
  }
  const canceled = await invoke("cancel");
  assert.equal(canceled.client_cancelled, true);
  check(await invoke("recovery"));
  const eof = await invoke("eof");
  const fd = openSync(fixture, "r");
  const last = Buffer.alloc(1);
  try { assert.equal(readSync(fd, last, 0, 1, size - 1), 1); }
  finally { closeSync(fd); }
  assert.equal(eof.status, 200);
  assert.equal(eof.body.reads, 1);
  assert.equal(eof.body.reserved, 2);
  assert.equal(eof.body.fetched, 1);
  assert.equal(eof.body.answer.hex, last.toString("hex"));
  assert.equal(state.attempts.length, limits.invocations);
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [mode, ...args] = process.argv.slice(2);
  if (mode === "prepare" && args.length === 3) {
    console.log(await prepare(...args));
  } else if (mode === "run" && args.length === 5) {
    const [state, origin, fixture, expiry, results] = args;
    await runMatrix(state, origin, fixture, Number(expiry), results);
  } else {
    throw new Error("usage: run.mjs prepare STATE SECRETS FIXTURE | run STATE ORIGIN FIXTURE DEADLINE_MS RESULTS");
  }
}
