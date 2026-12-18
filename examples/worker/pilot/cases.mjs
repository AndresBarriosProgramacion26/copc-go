export const size = 81_123_042;
export const digest = "db2d56cdfa058bffccdc5d6019dae2fc9c6a551df10a5523c06c76a3e25a27fa";
const MiB = 1024 * 1024;
const ordinary = { width: 1000, calls: 32, bytes: 22 * MiB, points: 659424 };
export const cases = {
  normal: ordinary,
  large: { width: 1250, calls: 32, bytes: 28 * MiB, points: 1008704 },
  refuse1500: { width: 1500, calls: 12, bytes: 4 * MiB, error: "33554432 bytes" },
  refuse2000: { width: 2000, calls: 12, bytes: 4 * MiB, error: "33554432 bytes" },
  whole: { calls: 12, bytes: 4 * MiB, error: "5000000" },
  concurrent1: ordinary,
  concurrent2: ordinary,
  concurrent3: ordinary,
  concurrent4: ordinary,
  concurrent5: ordinary,
  concurrent6: ordinary,
  cancel: { width: 1000, calls: 2, bytes: 2 * MiB },
  recovery: ordinary,
  eof: { calls: 1, bytes: 2 },
};
export const authorization = { bucket: "copc-go-worker-pilot", worker: "copc-go-r2-pilot" };
export const ids = ["upload", ...Object.keys(cases)];
export const limits = {
  invocations: ids.length,
  reads: Object.values(cases).reduce((n, c) => n + c.calls, 0),
  fetchedBytes: Object.values(cases).reduce((n, c) => n + c.bytes, 0),
  uploadBytes: size,
};
export function key(prefix) {
  return `${prefix}/autzen-classified.copc.laz`;
}

// Reserve the entire length before issuing a get. Bounds are known because
// only the fixed checksum-verified object can be uploaded.
export function rangeBytes(range) {
  if (range === undefined) return size;
  if (!range || typeof range !== "object") throw new Error("invalid range");
  const int = (v) => Number.isSafeInteger(v) && v >= 0;
  if (Object.keys(range).some((k) => !["offset", "length", "suffix"].includes(k))) {
    throw new Error("unknown range");
  }
  if (range.suffix !== undefined) {
    if (!int(range.suffix) || range.suffix === 0 || range.offset !== undefined || range.length !== undefined) {
      throw new Error("invalid suffix");
    }
    return range.suffix;
  }
  const offset = range.offset ?? 0;
  if (!int(offset) || offset >= size) throw new Error("invalid offset");
  if (range.length === undefined) return size - offset;
  if (!int(range.length) || range.length === 0) throw new Error("invalid length");
  return range.length;
}

export function boundedBucket(bucket, objectKey, plan, { stall = false, deadline = Infinity } = {}) {
  const counts = { reads: 0, reserved: 0, fetched: 0, backendBodies: 0 };
  return {
    counts,
    binding: {
      async get(k, opts) {
        if (Date.now() >= deadline) throw new Error("pilot expired");
        if (k !== objectKey || (opts && Object.keys(opts).some((p) => p !== "range"))) {
          throw new Error("pilot get denied");
        }
        const bytes = rangeBytes(opts?.range);
        if (counts.reads + 1 > plan.calls || counts.reserved + bytes > plan.bytes) {
          throw new Error("pilot read budget exhausted");
        }
        counts.reads++;
        counts.reserved += bytes;
        const object = await bucket.get(k, opts?.range === undefined ? undefined : { range: opts.range });
        if (object === null) return null;
        if (object.size !== size || (object.range?.length ?? object.size) > bytes) {
          throw new Error("unexpected backend object or range");
        }
        let bodyRead = false;
        return {
          async arrayBuffer() {
            if (bodyRead) throw new Error("pilot body already consumed");
            bodyRead = true;
            const data = await object.arrayBuffer();
            counts.backendBodies++;
            counts.fetched += data.byteLength;
            if (data.byteLength > bytes) throw new Error("backend exceeded reserved range");
            // Deterministically keep the first real body promise pending at
            // the Go await boundary through the intentional client disconnect.
            if (stall) await new Promise((resolve) => setTimeout(resolve, 6000));
            return data;
          },
        };
      },
    },
  };
}
