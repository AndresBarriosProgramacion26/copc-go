# Bounded R2 staging pilot

This pilot wraps the example Worker for a fixed set of authenticated queries
of the public [Autzen COPC fixture](https://s3.amazonaws.com/hobu-lidar/autzen-classified.copc.laz).
The pilot has its own Worker entry point.

## Run locally

Install the example's development dependencies and build the Wasm from the
`examples/worker` directory. Supply a local copy of the 81,123,042-byte fixture
and a temporary directory outside the checkout.

```sh
npm install
GOTOOLCHAIN=go1.26.12 ./build.sh
node pilot/local.mjs /path/to/autzen-classified.copc.laz /path/to/local-temp
```

The script checks the fixture SHA-256
`db2d56cdfa058bffccdc5d6019dae2fc9c6a551df10a5523c06c76a3e25a27fa`, rejects
unauthorized requests, checks the read budget before any binding call, then
runs the one-shot matrix against Miniflare's simulated R2. The local Worker
and its data are disposed at the end.

## Approved staging procedure

A live run requires authorization for a dedicated private bucket and dedicated
Worker, including their deletion after the run. The runner verifies the known
file size and checksum, writes one-time per-case credentials into a private
state and secrets file, and refuses a second execution of the same state.
Create the files outside the checkout using:

```sh
umask 077
node pilot/run.mjs prepare /path/to/state.json /path/to/secrets.json /path/to/autzen-classified.copc.laz
```

The command prints the unique object prefix. The operator uses that prefix and
an absolute deadline (Unix milliseconds, at most 20 minutes ahead and leaving
time for cleanup) to configure the approved Worker in a private Wrangler file.
The relevant settings used in this measurement were:

```toml
name = "copc-go-r2-pilot"
account_id = "<approved account ID>"
main = "/path/to/examples/worker/pilot/worker.mjs"
compatibility_date = "2026-10-01"
workers_dev = true
preview_urls = false

[limits]
cpu_ms = 30000

[observability]
enabled = true
head_sampling_rate = 1

[[r2_buckets]]
binding = "COPC_BUCKET"
bucket_name = "copc-go-worker-pilot"

[vars]
PILOT_PREFIX = "<prefix from prepare>"
PILOT_END_MS = "<absolute deadline in milliseconds>"
```

Use an explicit authenticated account with its existing Workers Paid plan.
Check both names are unused before creating the private bucket. Deploy only
the pilot entry point using the private config and
`wrangler deploy --secrets-file /path/to/secrets.json`. Keep invocation
headers out of captured logs. Wrangler's real-time log stream can be
sanitized to retain just outcomes, CPU/wall timing, and pilot measurements:

```sh
wrangler tail copc-go-r2-pilot --format json --config /path/to/wrangler.toml \
  | python3 pilot/tail.py > /path/to/tail-results.jsonl
```

Then make the one authorized run with the same deadline, origin from the
deployment output, and prepared state:

```sh
node pilot/run.mjs run /path/to/state.json https://copc-go-r2-pilot.example.workers.dev \
  /path/to/autzen-classified.copc.laz DEADLINE_MS /path/to/results.jsonl
```

The runner issues exactly 15 invocations on success, with no redirects or
request retries. It records every attempted case before sending the request.
The Worker requires the corresponding distinct credential and accepts only
its fixed routes, with no arbitrary keys or query parameters. The upload is
one conditional, checksum-verified streaming put with exact Content-Length.
Each read reserves a call and requested bytes before calling R2, even if the
read fails. The total per-case reservation is 327 Class B gets and
228,589,570 bytes (218 MiB plus two bytes). Each token is used once by the
one-shot client. The Worker additionally rejects reuse in the same isolate.
Its in-memory token set is isolate-local, so keep credentials private and
use the single runner process. Stop on unexpected failures without retrying
the matrix.

Capture the tail results before deleting the Worker. If available, also
capture the [isolate memory measurements](#isolate-memory-telemetry) within
the approved time window. Allow for the cleanup reserve and do not extend
the resource lifetime waiting for analytics to arrive. Delete the exact
uploaded object and private bucket after stopping the Worker. Verify both
resource names are absent in the authenticated account, then remove the
credential state and secrets. Reserve administration and cleanup operations
within the approved run budget.

## Live measurements — 2026-12-18

The dedicated `copc-go-r2-pilot` Worker ran with real R2 in the private
`copc-go-worker-pilot` Standard bucket. The unmodified Go Worker source was
[copc-go d79adce](https://github.com/solomonsealed/copc-go/commit/d79adcecf24951203e4585932bdfb8ab914b0020).
It was built on Linux amd64 with Go 1.26.12, using `-trimpath`,
`-ldflags="-s -w"` and disabled VCS stamping in a worktree. The Wasm was
7,899,695 bytes, SHA-256
`c28c5aa13a93066e10a3270a143889a91a452ae9a21253fb2ed67a895e49f261`.
Wrangler 4.152.0 deployed the pilot wrapper in this directory as Worker version
`a8d2ad37-fdea-4bad-b8ce-5c5e2e3cb233`; Node 22.23.3 ran the client. The wrapper
`worker.mjs` SHA-256 was
`8a8f96ed22e03e523ab94a7561dcc4fbed2cc96a6f294efd7e136544bf0952d7`.

The fixture uploaded once in 24.83 s and R2 returned the expected size and
SHA-256. The query squares start at (637000, 851000), resolution 1. The default
Go query limits are 5 million points, 32 MiB decoded data, a 25-second
per-turn deadline, and a 4 MiB per-request byte limit. The accepted point
counts and refusal reasons matched the local rehearsal.

| Case | Result | Client elapsed | Worker CPU | R2 reads | Fetched bytes | Go memory |
|---|---|---:|---:|---:|---:|---:|
| 1,000 ft | 659,424 points | 5.89 s | 1,905 ms | 22 | 16,912,765 | 35.4 MiB |
| 1,250 ft | 1,008,704 points | 5.29 s | 2,290 ms | 24 | 22,883,790 | 42.9 MiB |
| 1,500 ft | decoded-byte refusal | 307 ms | 8 ms | 3 | 10,632 | |
| 2,000 ft | decoded-byte refusal | 345 ms | 5 ms | 3 | 10,632 | |
| Whole file | point-limit refusal | 340 ms | 5 ms | 3 | 10,632 | |
| Six 1,000 ft concurrently | 659,424 points each | 3.98–23.27 s | 1,614–2,121 ms each | 132 | 101,476,590 | 48.4 MiB peak |
| Client disconnect | canceled, Go deadline 504 | 1.20 s client / 3.00 s handler | 3 ms | 1 | 589 | |
| Recovery query | 659,424 points | 5.72 s | 2,007 ms | 22 | 16,912,765 | 48.4 MiB |
| Two-byte range crossing EOF | exact final byte (one byte) | 176 ms | 1 ms | 1 | 1 | |

The six concurrent queries and the cancellation/recovery pair reported the
same isolate ID. For cancellation, the wrapper read the first actual R2
body, deliberately delayed the promise delivered to Go, and the client
aborted after 1.2 seconds. The live handler logged the HTTP 504 deadline at
3.00 seconds and the next query succeeded in that isolate. This demonstrates
recovery from a deliberately stalled await after a real read in production.
The behavior of naturally stuck R2 I/O itself remains unmeasured. The
binding's `get()` options cover range, conditional access and SSE-C, with no
`AbortSignal` option. Go's deadline can release the query while a backend
operation remains outstanding.
[Workers R2 binding](https://developers.cloudflare.com/workers/runtime-apis/bindings/r2/#r2getoptions)
Cloudflare allows HTTP `waitUntil` work for up to 30 seconds after a client
disconnect or response. The query uses a shorter deadline to leave time for
cleanup. [Request lifetime](https://developers.cloudflare.com/workers/runtime-apis/context/#waituntil)

Cloudflare's real-time tail captured 15 invocation outcomes, 14 `ok` and
the intended `canceled` request. There were no uncaught exceptions, CPU limit
or memory limit outcomes. CPU time from the tail totaled 17,866 ms. Go's
`memory_bytes` peaked at 50,724,864 bytes (48.4 MiB). All 15 retained tail
records have outcome and CPU/wall timing fields, but no numeric isolate
memory measurement. A later scoped analytics read returned no memory data.
See below for the two historical attempts and how to capture these metrics
during a pilot.

### Isolate memory telemetry

Cloudflare's [memory usage metrics](https://developers.cloudflare.com/workers/observability/metrics-and-analytics/#runtime)
report V8 isolate memory at invocation end, including shared memory for
concurrent requests. The 128 MB limit applies to the whole isolate. These
are invocation-end observations. The transient memory peak during a query
may be higher. The pilot recorded zero `exceededMemory` outcomes. The
runtime can replace an isolate after exceeding the limit while allowing
in-flight requests to finish. Keep the numeric memory observations alongside
Go's `memory_bytes` and the invocation outcomes.
[Workers limits and memory errors](https://developers.cloudflare.com/workers/platform/limits/#memory)

For a separately authorized run, read the **Runtime** memory usage panel
for the pilot Worker and select only its version and run interval. For a
reproducible export, Cloudflare's [Analytics SQL API](https://developers.cloudflare.com/analytics/sql-api/query-api/)
also exposes `events.workersInvocations`. With an existing credential that
has Account Analytics Read permission, use the exact approved Worker name,
account, and UTC start/end times. For this 15-invocation matrix, for example:

```sh
cf sql query \
  "SELECT timestamp, scriptName, scriptVersion, status, memoryUsageBytes, sampleInterval FROM events.workersInvocations WHERE scriptName = 'copc-go-r2-pilot' ORDER BY timestamp LIMIT 16" \
  --scope-account '<approved account ID>' \
  --time-since '<pilot start UTC>' \
  --time-until '<pilot end UTC>'
```

The limit of 16 leaves room for one additional returned row. Record the
returned row count, version ID and sample intervals, and check them against
the 15 retained tail events. The dataset uses adaptive sampling. Individual
rows may be missing or represent multiple events, so even a matching count
should be interpreted with the sampling weights and outcomes. If using a
summary instead of individual rows, the
[GraphQL memory metrics](https://developers.cloudflare.com/changelog/post/2026-06-30-memory-usage-metrics/)
expose `memoryUsageBytesP50`, `memoryUsageBytesP90`, `memoryUsageBytesP99`
and `memoryUsageBytesP999` in `workersInvocationsAdaptive.quantiles`.
Filter the query by the same exact `scriptName` and UTC bounds, and request
`sum.requests` with the quantiles. Retain the analytics
output with the other sanitized pilot results. Analytics queries read
existing telemetry and have no additional charge under the current
[observability pricing](https://developers.cloudflare.com/observability/logs/datasets/#pricing).

For the 2026-12-18 pilot, the retained 15 tail timestamps span 03:03:33.746
through 03:04:18.755 UTC. At 06:18 UTC, after removal of the dedicated
Worker, we queried `workersInvocationsAdaptive` with the exact script name
`copc-go-r2-pilot` and time interval 03:02:00–03:06:00 UTC, requesting
`sum.requests`, `sum.errors` and all four memory quantiles. The GraphQL API
returned HTTP 200 and an empty array. At 06:19 UTC, the equivalent
`events.workersInvocations` SQL query also returned HTTP 200 and zero
rows. The SQL response reported an adaptive-tier multiplier of 1.0. The
historical read therefore cannot establish numeric isolate memory or a
memory headroom estimate for this deployment. Both queries used existing
read authorization, and neither invoked the Worker nor changed resources.
Retain memory metrics while the pilot is still available whenever the
analytics ingestion timing permits, rather than relying on access after
cleanup.

### Operations and cleanup

The wrapper counted 211 actual attempted R2 gets (including the canceled
request), reserving 158,218,397 bytes and receiving 158,218,396. The one-byte
difference is the shortened EOF read. It submitted one conditional put of
81,123,042 bytes. The operator additionally ran one bucket-create command,
two bucket-list commands for its preflight/postflight, one exact object
delete and one bucket delete. Cloudflare classifies put/list/create as Class
A and the deletes as free. These are the observed application and
administrative commands. Monthly billable operations and rounding are
account-level. No account changes or additional resources were necessary.

- 03:02:03 UTC – dedicated private bucket created
- 03:02:35 – Worker deployment succeeded
- 03:05:04 – Worker deletion succeeded
- 03:05:26 – exact object deletion completed
- 03:05:27 – bucket deletion succeeded
- 03:05:30 – authenticated bucket listing omitted the bucket, and deployment
  lookup returned Worker-not-found code 10007

Cleanup completed 3 minutes 29 seconds after creating the resources began.
The local one-time credential files were removed after cleanup. At the
published marginal rates, the recorded storage, operations and CPU/request
usage amount to less than $0.001 before account-level rounding, included
allowances and observability charges. Actual billing was not queried.
See the [R2 pricing](https://developers.cloudflare.com/r2/pricing/) and
[Workers pricing](https://developers.cloudflare.com/workers/platform/pricing/)
documentation.
