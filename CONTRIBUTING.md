# Contributing to copc-go

Start with a clean checkout and the Go version in [go.mod](go.mod). From the
repository root, run:

```sh
./scripts/check
```

With `GOWORK=off`, it runs gofmt, `go mod tidy -diff`, vet, the race tests and the
JS and WASI builds, as CI's `verify` job does. Downloading dependencies can
require a network connection. The root suite replays the [checked-in reference
corpus](consistency/README.md#versions) without installing Python, Node or PDAL.
To run a single query against a local fixture, follow the
[quick start](README.md#query-a-local-file-first).

For checks beyond the replay, use the commands in the
[consistency guide](consistency/README.md#running). Record the tool versions for
a live PDAL comparison. Public-data runs are
optional and explicitly enabled with `COPC_PUBLIC_LIVE=1`. Report them separately
from the recorded corpus.

`gridcog` has its own module. It pins a fetchable GeoTIFF revision and uses the
local COPC checkout. Run its CI checks separately from the repository root.

```sh
GOWORK=off go -C gridcog vet ./...
GOWORK=off go -C gridcog test -race ./...
```

The [consistency guide](consistency/README.md#what-is-not-checked-here) describes
the optional live raster comparison. The standalone `consistency/golazgate`
tool is also outside the root suite.

## Sending a change

Target `main` for an independent PR. For a stacked change, target the parent
branch and state the merge order. After the parent lands, retarget the PR, review
the new diff, and rerun checks. Cross-repository work should link the provider PR
and test a fetchable module version from the consumer with `GOWORK=off`, not just
a sibling checkout.

For decoding or gridding changes, state the LAS point format, fields, coordinate
units and memory bound. For a remote query, report transferred bytes or request
count, and test a read through the last byte when the affected path reaches EOF.
Say which fixtures or outputs changed and which consumers could notice.

## Release candidates

Follow the [release checklist](https://github.com/solomonsealed/copc-go/issues/13).
Record the candidate commit, Go version, platforms, dependency and migration
notes, compatibility results and a downstream check (or why none applies).
From that commit, open a generated COPC with an independent reader such as PDAL
and compare point counts and bounds for the same query, or run a downstream
grid example and compare its cell counts and values. State the exact commands
and reference versions used; don't substitute the recorded corpus for a live
check.
