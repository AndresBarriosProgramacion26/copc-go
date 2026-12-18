# v0.1.0 release notes (draft)

## Highlights

- Read LAS, LAZ and COPC point clouds from local files and zarr-go stores,
  query selected spatial bounds, resolutions and fields, and build COPC
  files with bounded planned memory.
- Grid points with explicit point placement and write COGs through the
  separately installable `gridcog` module, which uses geotiff-go v0.1.0.
- Finish HTTP and S3 reads using object sizes, including LAZ and EVLR reads
  that reach EOF. Requires Go 1.26 and zarr-go v0.3.0.
- The Worker example sets explicit query limits, runs queries in turns, and
  applies a per-query deadline. Local simulated R2 checks cover recovery
  after a stalled read. A [bounded staging pilot](examples/worker/pilot/README.md)
  measured real R2 latency, CPU, reads and bytes and verified recovery after
  a deliberately stalled await and client disconnect. Total isolate memory
  and naturally stuck R2 I/O remain open in [#10](https://github.com/solomonsealed/copc-go/issues/10).

## Compatibility verification

The [consistency guide](consistency/README.md) enumerates recorded and live
reference versions and coverage. CI's live suite builds copcverify at
`c7d8c5ac41e3d300b93ecc02ae94a71975e81ac9` and runs it along with
copc-validator 0.4.5. Offline replay checks the recorded answers, including
the precise bytes of the seven validated builds.

The public-file checks below passed on the dependency commit
`e4c0f8df039359f6f192bdfa15b3cfae1facd52b` from
[#35](https://github.com/solomonsealed/copc-go/pull/35), with Go 1.26.12
on Linux amd64 and zarr-go v0.3.0. The reference environment was PDAL 2.10.2,
python-pdal 3.5.5, Python 3.14.10, laspy 2.7.0, lazrs 0.8.2, LASzip 3.5.0,
NumPy 2.5.4, Node 22.23.3, copc-validator 0.4.5 and the pinned copcverify.

| Test | Result |
| --- | --- |
| `TestAutzenQueries` | 40 random queries on 278 nodes matched PDAL's point multisets. The full 10,653,336-point file matched `readers.las`. |
| `TestRemoteCOPC` | Six queries per object matched PDAL over HTTP. Autzen required 46 requests and 25.0 MB, Sofi 21 requests and 9.1 MB, and Millsite 29 requests and 12.1 MB. |
| `Test3DEPQueries` | 30 random queries of the 4,418,657-point Virginia tile, with 307 nodes, matched PDAL. |
| `TestPublicBuild` | Both builds preserved the exact input point multisets, passed 10 random query comparisons each, and passed copcverify and copc-validator's deep checks. |

The public build test also ran with fresh PDAL `writers.copc` reference
files. The Autzen build yielded 257 nodes and cumulative point-count ratios
of 1.03, 0.81, 0.86, 1.13, 1.01 and 1.00 by level. The 3DEP build yielded
99 nodes and ratios of 1.02, 0.83, 1.17, 1.27 and 1.00. All were within the
test's 0.70–1.30 bounds. copc-validator reported one warning for Autzen's
8-bit RGBI sample values. It reported zero failures on either file and zero
warnings for 3DEP.

### Reproduce the public run

Use the existing [live test setup](consistency/README.md#running), including
copcverify and copc-validator. Place these files under `consistency/out/public`.

| File | SHA-256 |
| --- | --- |
| [autzen-classified.copc.laz](https://s3.amazonaws.com/hobu-lidar/autzen-classified.copc.laz) | `db2d56cdfa058bffccdc5d6019dae2fc9c6a551df10a5523c06c76a3e25a27fa` |
| [autzen.laz](https://s3.amazonaws.com/hobu-lidar/autzen.laz) | `944b947501156e45df1b3b9d25bc1dc04ff5ef377e7e169576ba59231c2896ba` |
| `3dep.copc.laz`, the [Virginia 3DEP tile](https://planetarycomputer.microsoft.com/api/stac/v1/collections/3dep-lidar-copc/items/USGS_LPC_VA_SouthamptonHenricoWMBG_2019_B19_18sth355135) | `86f550c5acbec48d55a9fa8377c6bf16cf3ce914477b75772654c006ee90e1ed` |

The remote comparisons also read `sofi.copc.laz` and `millsite.copc.laz`
under `https://s3.amazonaws.com/hobu-lidar/`. Generate the two reference
builds for the density comparison in the optional study directory.

```sh
mkdir -p consistency/out/study
pdal translate consistency/out/public/autzen.laz consistency/out/study/autzen.pdal.copc.laz \
  --writer writers.copc --writers.copc.threads=4
pdal translate consistency/out/public/3dep.copc.laz consistency/out/study/3dep.pdal.copc.laz \
  --writer writers.copc --writers.copc.threads=4
GOWORK=off COPC_PYTHON=.venv/bin/python COPCVERIFY=/path/to/copcverify COPC_PUBLIC_LIVE=1 \
  go test ./consistency/ -count=1 -v -timeout 45m \
  -run '^(TestAutzenQueries|TestRemoteCOPC|Test3DEPQueries|TestPublicBuild)$'
```

## Remaining release steps

Confirm default-branch CI on the commit to be tagged, including live
consistency. Publish the root v0.1.0 tag and release notes. The nested
`gridcog` module now requires geotiff-go v0.1.0. Once the root release is available, update
`gridcog` to require copc-go v0.1.0, verify its installation from another
module, and tag `gridcog/v0.1.0`.
