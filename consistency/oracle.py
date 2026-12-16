"""The oracle for the Go consistency tests: laspy with both LAZ backends, and PDAL
through python-pdal.

Reads JSON requests, one per line, from stdin and answers each with one JSON line
on stdout: {"ok": ...result...} or {"error": "...", "type": "..."}.

Run by the Go tests (COPC_PYTHON=.venv/bin/python go test ./consistency); it can
also be driven by hand:

    echo '{"op": "versions"}' | .venv/bin/python consistency/oracle.py

The corpus itself comes from corpus.py, in its own process: python-pdal, imported
here, breaks forking.
"""

import base64
import hashlib
import importlib.metadata
import json
import os
import sys
import tempfile
import traceback
import warnings

import numpy as np

warnings.simplefilter("ignore")

import laspy  # noqa: E402
import lazrs  # noqa: E402
import pdal  # noqa: E402
from laspy import LazBackend  # noqa: E402


def sha(b) -> str:
    return hashlib.sha256(bytes(b)).hexdigest()[:24]


# ---------------------------------------------------------------------------
# Points as multisets, in raw integers

# The columns compared with PDAL: PDAL gives coordinates as doubles, which turn
# back into the integers on disk, and scan angles in degrees, which are left out.
ROW = [("X", "<i4"), ("Y", "<i4"), ("Z", "<i4"), ("Intensity", "<u2"), ("ReturnNumber", "u1"),
       ("NumberOfReturns", "u1"), ("Classification", "u1"), ("UserData", "u1"), ("PointSourceId", "<u2"),
       ("GpsTime", "<u8")]
COLOR = [("Red", "<u2"), ("Green", "<u2"), ("Blue", "<u2")]
NIR = [("Infrared", "<u2")]


def rows_of_pdal(arr, scale, offset):
    """The sorted rows of the points PDAL returned, as raw integers."""
    names = arr.dtype.names
    dtype = list(ROW)
    if "GpsTime" not in names:
        dtype.remove(("GpsTime", "<u8"))
    if "Red" in names:
        dtype += COLOR
    if "Infrared" in names:
        dtype += NIR
    rows = np.zeros(len(arr), dtype=dtype)
    for i, axis in enumerate("XYZ"):
        rows[axis] = np.rint((arr[axis] - offset[i]) / scale[i]).astype(np.int64)
    for name, _ in dtype[3:]:
        if name == "GpsTime":
            rows[name] = np.frombuffer(arr[name].astype("<f8").tobytes(), dtype="<u8")
        else:
            rows[name] = arr[name]
    if "ScanChannel" not in names:
        # In formats 0 to 5 PDAL makes class 12, which means overlap, a class of
        # never classified with its Overlap flag.
        rows["Classification"] = np.where(arr["Overlap"] != 0, 12, rows["Classification"])
    rows.sort()
    return rows


def rows_of_pipeline(p, scale, offset):
    """The sorted rows of what a pipeline read. PDAL 2.10 gives no arrays at all for
    no points, where 2.8 gave one empty array: the rows are none either way."""
    if not p.arrays:
        return np.zeros(0, dtype=ROW)
    return rows_of_pdal(p.arrays[0], scale, offset)


def multiset(rows):
    return {"count": len(rows), "digest": sha(rows.tobytes())}


def header_scale(path):
    with laspy.open(path) as f:
        return list(map(float, f.header.scales)), list(map(float, f.header.offsets))


# ---------------------------------------------------------------------------
# Operations


def op_versions(req):
    import laszip
    return {
        "python": sys.version.split()[0],
        "laspy": laspy.__version__,
        "lazrs": importlib.metadata.version("lazrs"),
        "laszip": ".".join(map(str, laszip.get_version()[:3])),
        "numpy": np.__version__,
        "python-pdal": pdal.__version__,
        "pdal": pdal.info.version,
    }


def bounds_option(bounds):
    return "([%r,%r],[%r,%r],[%r,%r])" % (bounds[0], bounds[3], bounds[1], bounds[4], bounds[2], bounds[5])


def op_copc_query(req):
    """What readers.copc returns for bounds and a resolution."""
    path = req["path"]
    stage = {"type": "readers.copc", "filename": path}
    if req.get("bounds"):
        stage["bounds"] = bounds_option(req["bounds"])
    if req.get("resolution"):
        # As a string: PDAL formats a JSON number with 15 significant digits, which
        # moves a resolution of exactly half the spacing across a level.
        stage["resolution"] = repr(float(req["resolution"]))
    p = pdal.Pipeline(json.dumps([stage]))
    p.execute()
    meta = p.metadata["metadata"]["readers.copc"]
    scale = [meta[f"scale_{a}"] for a in "xyz"]
    offset = [meta[f"offset_{a}"] for a in "xyz"]
    return multiset(rows_of_pipeline(p, scale, offset))


def op_read_laspy(req):
    """Reads a file through laspy with one backend and returns the digests of the
    records, and of its sorted rows if asked."""
    backend = {"laszip": LazBackend.Laszip, "lazrs": LazBackend.Lazrs}[req["backend"]]
    with laspy.open(req["path"], laz_backend=backend) as f:
        las = f.read()
    return {"points": len(las.points), "records": sha(las.points.array.tobytes())}


def op_read_pdal(req):
    """Reads a LAS, LAZ or COPC file through PDAL's readers.las, as sorted rows."""
    path = req["path"]
    p = pdal.Pipeline(json.dumps([{"type": "readers.las", "filename": path}]))
    p.execute()
    scale, offset = header_scale(path)
    return multiset(rows_of_pipeline(p, scale, offset))


def op_copc_levels(req):
    """The points per level of a COPC file, read with its hierarchy by laspy."""
    with laspy.CopcReader.open(req["path"]) as f:
        levels = {}
        for node in f.root_page.entries.values():
            if node.point_count > 0:
                levels[node.key.level] = levels.get(node.key.level, 0) + node.point_count
        info = f.copc_info
        return {"levels": levels, "spacing": float(info.spacing), "center": [float(c) for c in info.center], "halfsize": float(info.halfsize)}


def op_gdal_grid(req):
    """What writers.gdal makes of a file: the bands of a raw ENVI raster, as base64 of
    little-endian doubles, and its transform."""
    with tempfile.TemporaryDirectory() as tmp:
        out = os.path.join(tmp, "grid.envi")
        stage = {"type": "writers.gdal", "filename": out, "gdaldriver": "ENVI", "data_type": "double",
                 "nodata": -9999, "output_type": ",".join(req["stats"]), "resolution": repr(float(req["resolution"]))}
        if req.get("radius"):
            stage["radius"] = repr(float(req["radius"]))
        if req.get("bin"):
            stage["binmode"] = True
        pipeline = [{"type": "readers.las", "filename": req["path"]}, stage]
        pdal.Pipeline(json.dumps(pipeline)).execute()
        header = open(out + ".hdr").read() if os.path.exists(out + ".hdr") else open(os.path.splitext(out)[0] + ".hdr").read()
        fields = {}
        for line in header.splitlines():
            if "=" in line:
                k, v = line.split("=", 1)
                fields[k.strip()] = v.strip()
        width, height, bands = int(fields["samples"]), int(fields["lines"]), int(fields["bands"])
        data = np.fromfile(out, dtype="<f8").reshape(bands, height, width)
        info = fields["map info"].strip("{}").split(",")
        return {
            "width": width, "height": height,
            "transform": [float(info[5]), 0.0, float(info[3]), 0.0, -float(info[6]), float(info[4])],
            "bands": {name: base64.b64encode(data[i].tobytes()).decode() for i, name in enumerate(req["stats"])},
        }


def op_exit(req):
    return None


OPS = {name[3:]: fn for name, fn in globals().items() if name.startswith("op_")}


def main():
    out = sys.stdout
    sys.stdout = sys.stderr  # nothing but answers on the real stdout
    for line in sys.stdin:
        req = json.loads(line)
        try:
            result = OPS[req["op"]](req)
            resp = {"ok": result}
        except Exception as e:  # the Go test decides whether a refusal is right
            resp = {"error": str(e) or type(e).__name__, "type": type(e).__name__, "trace": traceback.format_exc()}
        out.write(json.dumps(resp) + "\n")
        out.flush()
        if req["op"] == "exit":
            break


if __name__ == "__main__":
    main()
