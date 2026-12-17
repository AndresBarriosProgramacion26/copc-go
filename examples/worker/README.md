# A COPC query in a Cloudflare Worker

A Worker, in Go, that answers queries from an R2 bucket: only the hierarchy pages and
node chunks a query reaches are read, and nodes decode one after another in the single
thread a Worker has.

```sh
npm install
./build.sh
npx wrangler r2 object put copc-files/autzen.copc.laz --file autzen.copc.laz --local
npx wrangler dev --local
curl 'http://localhost:8787/query?key=autzen.copc.laz&minx=637000&miny=851000&maxx=638000&maxy=852000&resolution=1'
```

```json
{"points":659424,"classification":{"0":169429,"2":468513,"5":5931,"6":12179,...},"min_z":415.49,"max_z":598.15,"requests":22,"bytes_read":16912765,"ms":1658,"memory_bytes":46006272}
```

To reproduce the size job, use Go 1.26.12: run `GOTOOLCHAIN=go1.26.12 ./build.sh`
from this directory. The script reports the Go version that built the Wasm
and copies `wasm_exec.js` from that same toolchain. The root module still
accepts the Go version specified in `go.mod`.

That answer came from Cloudflare's own runtime, workerd, with wrangler's simulation of
R2 on an Apple M1: 659,424 points, the count PDAL's `readers.copc` gives for the same
bounds and resolution, from 17 MB of an 81 MB file. To find them, the query decodes X, Y,
Z and classification for the 1.4 million points of the nodes it reaches. The module is
8.8 MB, 2.4 MB gzipped.

## Memory

A Worker has 128 MB for the module, Go and JavaScript together. Go can't recover from
running out of it, and WebAssembly never gives memory back once it has taken it. So the
Worker sets every limit of `copc.Options`, and refuses a query before decoding anything if
it would pass them: `MAX_POINTS`, 5 million by default, and `MAX_DECODED_BYTES`, 32 MiB of
columns and records. Past 32 MiB, Go collects garbage sooner than it would by default. And
`worker.mjs` has queries take turns.

Measured locally, where `memory_bytes` is what Go has taken from the Worker:

| query | decodes | answer | Go's memory |
|---|---|---|---|
| the one above | 1.4 million points, 20 MiB | in 1.7 s | 44 MiB |
| a square 1,500 feet across, at the same resolution | 2.2 million points, 30 MiB | in 2.6 s | 52 MiB |
| a square 2,000 feet across | would be 4.4 million points, 57 MiB | refused in 11 ms | |
| the whole file | would be 10.7 million points | refused in 7 ms, by `MAX_POINTS` | |
| six of the first at once | 1.4 million points each, in turn | each in 1.6 s, the last after 9.9 s | 52 MiB |

Without turns, five queries at once took Go to 105 MiB. With Go's default garbage
collection, the first query repeated took it to 67 MiB.

A query waiting for its turn polls a timer of its own, because workerd cancels a request
that waits only on another one. A query whose client leaves still runs to the end
(`ctx.waitUntil`), so that the next one can go.

It has not been deployed against a real bucket. `npm run deploy` does that, with a bucket
named as in `wrangler.toml`.
