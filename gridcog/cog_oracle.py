"""Opens a COG the way a Python user would, with rasterio and, where they are installed,
rioxarray and rio-cogeo, and prints what they see as JSON. With a WKT, it says whether
the file's CRS is the one GDAL's own GeoTIFF of that WKT has.

    python cog_oracle.py PATH [WKT]
"""

import base64
import json
import os
import sys
import tempfile
import warnings

warnings.simplefilter("ignore")

import numpy as np  # noqa: E402
import rasterio  # noqa: E402
import rasterio.shutil  # noqa: E402
from rasterio.crs import CRS  # noqa: E402


def encode(a):
    return base64.b64encode(np.asarray(a, dtype="<f8").tobytes()).decode()


def transform_of(t):
    return [t.a, t.b, t.c, t.d, t.e, t.f]


def gdal_levels(path):
    """The overviews of the COG GDAL's own driver makes of the file's pixels, with the
    same options."""
    with rasterio.open(path) as src, tempfile.TemporaryDirectory() as tmp:
        if not src.overviews(1):
            return []
        plain = os.path.join(tmp, "plain.tif")
        with rasterio.open(plain, "w", **dict(src.profile, driver="GTiff")) as dst:
            dst.write(src.read())
        made = os.path.join(tmp, "made.tif")
        rasterio.shutil.copy(plain, made, driver="COG", compress="DEFLATE", predictor="YES", overview_resampling="AVERAGE")
        levels = []
        with rasterio.open(made) as cog:
            count = len(cog.overviews(1))
        for level in range(count):
            with rasterio.open(made, overview_level=level) as o:
                levels.append({"width": o.width, "height": o.height, "bands": [encode(o.read(i + 1)) for i in range(o.count)]})
        return levels


def gdal_crs(wkt):
    """The CRS GDAL reads from the GeoTIFF it writes itself for a WKT string."""
    with tempfile.TemporaryDirectory() as tmp:
        path = os.path.join(tmp, "crs.tif")
        with rasterio.open(path, "w", driver="GTiff", width=1, height=1, count=1, dtype="float64", crs=CRS.from_wkt(wkt)) as dst:
            dst.write(np.zeros((1, 1, 1)))
        with rasterio.open(path) as src:
            return src.crs


def main():
    path = sys.argv[1]
    with rasterio.open(path) as src:
        crs = src.crs
        out = {
            "driver": src.driver,
            "width": src.width,
            "height": src.height,
            "dtypes": list(src.dtypes),
            "nodata": src.nodata,
            "descriptions": list(src.descriptions),
            "transform": transform_of(src.transform),
            "epsg": crs.to_epsg() if crs else None,
            "wkt": crs.to_wkt() if crs else "",
            "layout": src.tags(ns="IMAGE_STRUCTURE").get("LAYOUT"),
            "compression": src.compression.name if src.compression else None,
            "area_or_point": src.tags().get("AREA_OR_POINT"),
            "blocks": [list(b) for b in src.block_shapes],
            "overviews": src.overviews(1),
            "bands": [encode(src.read(i + 1)) for i in range(src.count)],
        }
        if len(sys.argv) > 2:
            out["crs_same"] = bool(crs) and crs.to_wkt() == gdal_crs(sys.argv[2]).to_wkt()
    levels = []
    for level in range(len(out["overviews"])):
        with rasterio.open(path, overview_level=level) as src:
            levels.append({"width": src.width, "height": src.height, "bands": [encode(src.read(i + 1)) for i in range(src.count)]})
    out["levels"] = levels
    out["gdal_levels"] = gdal_levels(path)
    try:
        import rioxarray
    except ImportError:
        out["rioxarray"] = None
    else:
        da = rioxarray.open_rasterio(path, masked=True)
        out["rioxarray"] = {
            "shape": list(da.shape),
            "transform": transform_of(da.rio.transform()),
            "epsg": da.rio.crs.to_epsg() if da.rio.crs else None,
            "long_name": list(da.attrs["long_name"]) if isinstance(da.attrs.get("long_name"), (tuple, list)) else da.attrs.get("long_name"),
            "values": encode(da.values),
        }
    try:
        from rio_cogeo.cogeo import cog_validate
    except ImportError:
        out["cog_validate"] = None
    else:
        valid, errors, warns = cog_validate(path, strict=False, quiet=True)
        out["cog_validate"] = {"valid": valid, "errors": errors, "warnings": warns}
    print(json.dumps(out))


main()
