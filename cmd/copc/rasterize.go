package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/solomonsealed/geozarr-go/icechunksrc"
	icechunk "github.com/solomonsealed/icechunk-go"
	"github.com/solomonsealed/icechunk-go/storage"
	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/grid"
	"github.com/solomonsealed/copc-go/las"
)

func runRasterize(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("rasterize", flag.ExitOnError)
	resolution := fs.Float64("resolution", 1, "the side of a cell")
	radius := fs.Float64("radius", 0, "how far a point reaches: by default the resolution times the square root of 2")
	bin := fs.Bool("bin", false, "count each point only in the cell it falls in")
	stats := fs.String("stats", "min,max,mean,count", "statistics to compute")
	classes := fs.String("classes", "", "classes of points to count, as 2,6: by default all")
	terrain := fs.Bool("terrain", false, "write dem, dsm and chm instead of statistics")
	boundsArg := fs.String("bounds", "", "for COPC, the points in minx,miny,maxx,maxy")
	queryRes := fs.Float64("query-resolution", 0, "for COPC, stop at the level whose spacing is at most this")
	wkt := fs.String("wkt", "", "the coordinate reference system, for inputs without a WKT record")
	message := fs.String("message", "Rasterised by copc-go", "the Icechunk commit's message")
	fs.Parse(args)
	if fs.NArg() != 2 {
		usage()
	}
	input, output := fs.Arg(0), fs.Arg(1)
	if strings.HasSuffix(output, ".tif") || strings.HasSuffix(output, ".tiff") {
		return errors.New("this command writes COGs once geotiff-go is published, as the gridcog module does: write .zarr or .icechunk")
	}
	st, key, err := openStore(input)
	if err != nil {
		return err
	}
	fields := las.XYZ | las.Classification
	var p *las.Points
	crs := *wkt
	if f, err := copc.Open(ctx, st, key, nil); err == nil {
		q := copc.Query{Resolution: *queryRes, Fields: fields}
		if *boundsArg != "" {
			if q.Bounds, err = parseBounds(*boundsArg); err != nil {
				return err
			}
		}
		if p, err = f.Query(ctx, q); err != nil {
			return err
		}
		if crs == "" {
			crs = f.CRS()
		}
	} else {
		if *boundsArg != "" || *queryRes != 0 {
			return fmt.Errorf("-bounds and -query-resolution need a COPC file: %w", err)
		}
		r, err := copc.OpenLAZ(ctx, st, key, nil)
		if err != nil {
			return err
		}
		if p, err = r.ReadAll(ctx, fields); err != nil {
			return err
		}
		if crs == "" {
			crs = r.CRS()
		}
	}
	spec := grid.Spec{Resolution: *resolution, Radius: *radius, Bin: *bin}
	if *classes != "" {
		keep := map[uint8]bool{}
		for _, c := range strings.Split(*classes, ",") {
			v, err := strconv.ParseUint(strings.TrimSpace(c), 10, 8)
			if err != nil {
				return fmt.Errorf("classes: %w", err)
			}
			keep[uint8(v)] = true
		}
		spec.Keep = func(p *las.Points, i int) bool { return keep[p.Classification[i]] }
	}
	var layers []grid.Layer
	var frame grid.Frame
	if *terrain {
		if layers, frame, err = grid.Terrain(ctx, p, spec, nil); err != nil {
			return err
		}
	} else {
		for _, name := range strings.Split(*stats, ",") {
			switch strings.TrimSpace(name) {
			case "min":
				spec.Stats = append(spec.Stats, grid.Min)
			case "max":
				spec.Stats = append(spec.Stats, grid.Max)
			case "mean":
				spec.Stats = append(spec.Stats, grid.Mean)
			case "count":
				spec.Stats = append(spec.Stats, grid.Count)
			default:
				return fmt.Errorf("unknown statistic %q", name)
			}
		}
		g, err := grid.Build(ctx, p, spec)
		if err != nil {
			return err
		}
		layers, frame = g.Layers(), g.Frame
	}
	if strings.HasSuffix(output, ".icechunk") {
		if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
			return err
		}
		repo, err := icechunk.Create(ctx, storage.NewLocal(output), nil)
		if err != nil {
			return err
		}
		session, err := repo.WritableSession(ctx, "main")
		if err != nil {
			return err
		}
		ds, err := grid.Dataset(frame, layers, crs)
		if err != nil {
			return err
		}
		if err := icechunksrc.Write(ctx, session, "", ds, nil); err != nil {
			return err
		}
		_, err = session.Commit(ctx, *message, nil)
		return err
	}
	return grid.Write(ctx, zarr.NewLocalStore(output), "", frame, layers, crs)
}
