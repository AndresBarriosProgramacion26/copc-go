# Contributing to copc-go

Start with a clean checkout and the Go version in [go.mod](go.mod). From the
repository root, run:

```sh
export GOWORK=off
go mod download
go vet ./...
test -z "$(gofmt -l .)"
go test -race -timeout 30m ./...
```

Downloading dependencies can require a network connection. The root suite
replays the checked-in reference corpus without installing Python, Node or PDAL.
Once [#16](https://github.com/solomonsealed/copc-go/issues/16) lands, use its
`./scripts/check` for the root checks. The standalone offline query example is
tracked in [#18](https://github.com/solomonsealed/copc-go/issues/18).

For checks beyond the replay, use the commands in the
[consistency guide](consistency/README.md). Record the tool versions for a live
PDAL comparison; the reference selection is tracked in
[#12](https://github.com/solomonsealed/copc-go/issues/12). Public-data runs are
optional and explicitly enabled with `COPC_PUBLIC_LIVE=1`. Report them separately
from the recorded corpus. The root suite does not enter `gridcog` or the standalone
`consistency/golazgate` module. Check `gridcog` separately with the sibling
`geotiff-go` checkout and raster tools described in the consistency guide.
Record the sibling commit and run `GOWORK=off go test ./...` from `gridcog` in a
disposable checkout. If Go reports module updates are needed, record that result
under [#9](https://github.com/solomonsealed/copc-go/issues/9); a green root suite
does not validate this module or mean consumers can install it.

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
