"""Opens what the grid package wrote the way a Python user would, with xarray and
rioxarray (decode_coords="all", as rioxarray's documentation has it), and prints what
they see as JSON. It runs in its own environment: see
requirements-raster.txt.

    .venv-raster/bin/python consistency/raster_oracle.py zarr PATH
    .venv-raster/bin/python consistency/raster_oracle.py icechunk PATH
"""

import base64
import json
import sys
import warnings

warnings.simplefilter("ignore")

import numpy as np  # noqa: E402
import rioxarray  # noqa: E402,F401
import xarray as xr  # noqa: E402


def main():
    kind, path = sys.argv[1], sys.argv[2]
    if kind == "icechunk":
        import icechunk
        repo = icechunk.Repository.open(icechunk.local_filesystem_storage(path))
        session = repo.readonly_session("main")
        ds = xr.open_zarr(session.store, consolidated=False, zarr_format=3, decode_coords="all")
        message = next(iter(repo.ancestry(branch="main"))).message
    else:
        ds = xr.open_zarr(path, decode_coords="all")
        message = ""
    out = {"message": message, "variables": {}}
    for name, v in ds.data_vars.items():
        rio = v.rio
        t = rio.transform()
        crs = rio.crs
        bounds = rio.bounds()
        out["variables"][name] = {
            "dims": list(v.dims),
            "shape": list(v.shape),
            "dtype": str(v.dtype),
            "transform": [t.a, t.b, t.c, t.d, t.e, t.f],
            "bounds": list(bounds),
            "epsg": crs.to_epsg() if crs else None,
            "crs_valid": bool(crs),
            "values": base64.b64encode(np.asarray(v.values, dtype="<f8").tobytes()).decode(),
        }
    out["x"] = base64.b64encode(np.asarray(ds["x"].values, dtype="<f8").tobytes()).decode()
    out["y"] = base64.b64encode(np.asarray(ds["y"].values, dtype="<f8").tobytes()).decode()
    print(json.dumps(out))


main()
