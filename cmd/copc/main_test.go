package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
)

func corpusFile(name string) string {
	return filepath.Join("..", "..", "consistency", "testdata", "corpus", name)
}

func TestCommands(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	out := filepath.Join(dir, "out.copc.laz")
	if err := runTranslate(ctx, []string{corpusFile("terrain_pf7.las"), out}); err != nil {
		t.Fatal(err)
	}
	f, err := copc.Open(ctx, zarr.NewLocalStoreReadOnly(dir), "out.copc.laz", nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.Header().PointCount != 40000 {
		t.Errorf("%d points", f.Header().PointCount)
	}
	if err := runInfo(ctx, []string{out}); err != nil {
		t.Error(err)
	}
	if err := runInfo(ctx, []string{corpusFile("pf1_gps.las")}); err != nil {
		t.Error(err)
	}
	if err := runValidate(ctx, []string{"-deep", out}); err != nil {
		t.Error(err)
	}
	if err := runQuery(ctx, []string{"-bounds", "2000,4000,2050,4050", "-resolution", "1", out}); err != nil {
		t.Error(err)
	}
	zpath := filepath.Join(dir, "grid.zarr")
	if err := runRasterize(ctx, []string{"-resolution", "5", "-stats", "min,count", out, zpath}); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(zpath, "min")); err != nil {
		t.Error(err)
	}
	if err := runRasterize(ctx, []string{"-resolution", "5", "-bin", "-terrain", out, filepath.Join(dir, "terrain.icechunk")}); err != nil {
		t.Error(err)
	}
	if err := runRasterize(ctx, []string{"-resolution", "5", out, filepath.Join(dir, "grid.tif")}); err == nil {
		t.Error("COG output was accepted before geotiff-go exists")
	}
	if _, err := parseBounds("1,2,3"); err == nil {
		t.Error("three numbers were accepted as bounds")
	}
	if b, err := parseBounds("1,2,3,4,5,6"); err != nil || b.MaxZ != 6 {
		t.Errorf("bounds %+v, %v", b, err)
	}
}

// An input whose header does not hold its points gets the slow way round.
func TestTranslateOutsideBounds(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	data, err := os.ReadFile(corpusFile("terrain_pf7.las"))
	if err != nil {
		t.Fatal(err)
	}
	// The header's min X, moved inside the points.
	r, err := copc.OpenLAZ(ctx, zarr.NewLocalStoreReadOnly(filepath.Dir(corpusFile("x"))), "terrain_pf7.las", nil)
	if err != nil {
		t.Fatal(err)
	}
	h := *r.Header()
	h.Min[0] += 50
	copy(data, h.Marshal())
	in := filepath.Join(dir, "lie.las")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.copc.laz")
	if err := runTranslate(ctx, []string{in, out}); err != nil {
		t.Fatal(err)
	}
	if err := runValidate(ctx, []string{"-deep", out}); err != nil {
		t.Error(err)
	}
}
