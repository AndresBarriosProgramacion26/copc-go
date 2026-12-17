// Entry point of the Worker: instantiates the Go WebAssembly module on the first
// request (Workers forbid the randomness and timers the Go runtime needs at startup
// in global scope) and forwards requests to the handler it registers.
import "./build/wasm_exec.js";
import goModule from "./build/app.wasm";

let ready;

function startGo() {
  if (!ready) {
    ready = (async () => {
      const go = new Go();
      const instance = await WebAssembly.instantiate(goModule, go.importObject);
      go.run(instance); // runs main() until it blocks
      if (typeof globalThis.__goWorkerFetch !== "function") {
        throw new Error("the Go program did not register its handler");
      }
    })();
    ready.catch(() => {
      ready = undefined;
    });
  }
  return ready;
}

// Queries take turns: they share the isolate's memory, which WebAssembly never gives
// back, and Go's one event loop then serves one request's I/O at a time. A request
// waits on timers of its own, as the runtime cancels one that waits on another.
let busy = false;

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

export default {
  async fetch(request, env, ctx) {
    await startGo();
    while (busy) {
      await sleep(10);
    }
    busy = true;
    const answer = globalThis.__goWorkerFetch(request, env, ctx).finally(() => {
      busy = false;
    });
    // A query goes on if its client leaves, so that it lets the next one go.
    ctx.waitUntil(answer);
    return answer;
  },
};
