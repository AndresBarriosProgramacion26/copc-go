package grid

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	"github.com/solomonsealed/copc-go/las"
)

func points(xyz ...float64) *las.Points {
	n := len(xyz) / 3
	p := las.NewPoints(6, 0, las.XYZ|las.Classification, n)
	p.Scale = [3]float64{0.5, 0.5, 0.5}
	for i := range n {
		p.X[i] = int32(xyz[3*i] * 2)
		p.Y[i] = int32(xyz[3*i+1] * 2)
		p.Z[i] = int32(xyz[3*i+2] * 2)
	}
	return p
}

func TestBin(t *testing.T) {
	ctx := context.Background()
	// Cells of side 1 from (0, 0): 3 columns and 2 rows.
	p := points(0, 0, 1, 0.5, 0.5, 3, 2, 1, 5, 1, 0, 7)
	g, err := Build(ctx, p, Spec{Resolution: 1, Bin: true})
	if err != nil {
		t.Fatal(err)
	}
	if g.Width != 3 || g.Height != 2 {
		t.Fatalf("%d by %d cells", g.Width, g.Height)
	}
	// Row 0 is the northern one: y from 1 to 2.
	wantCount := []uint32{0, 0, 1, 2, 1, 0}
	for i, n := range wantCount {
		if g.Count[i] != n {
			t.Errorf("cell %d: count %d, want %d", i, g.Count[i], n)
		}
	}
	if g.Min[3] != 1 || g.Max[3] != 3 || g.Mean[3] != 2 {
		t.Errorf("cell 3: min %v, max %v, mean %v", g.Min[3], g.Max[3], g.Mean[3])
	}
	if g.Min[2] != 5 || g.Min[4] != 7 {
		t.Errorf("min %v", g.Min)
	}
	if !math.IsNaN(g.Min[0]) || !math.IsNaN(g.Max[1]) || !math.IsNaN(g.Mean[5]) {
		t.Errorf("empty cells: %v %v %v", g.Min, g.Max, g.Mean)
	}
	if tr := g.Transform(); tr != [6]float64{1, 0, 0, 0, -1, 2} {
		t.Errorf("transform %v", tr)
	}
}

func TestRadius(t *testing.T) {
	ctx := context.Background()
	f := &Frame{Width: 5, Height: 5}
	p := points(2.5, 2.5, 9)
	// A radius just above the distance to the nearest centres: the centre's four
	// neighbours are 1 away, the diagonals 1.41.
	g, err := Build(ctx, p, Spec{Resolution: 1, Radius: 1.1, Frame: f})
	if err != nil {
		t.Fatal(err)
	}
	sum := uint32(0)
	for _, n := range g.Count {
		sum += n
	}
	if sum != 5 {
		t.Errorf("a radius of 1.1 reached %d cells", sum)
	}
	g, err = Build(ctx, p, Spec{Resolution: 1, Frame: f})
	if err != nil {
		t.Fatal(err)
	}
	sum = 0
	for _, n := range g.Count {
		sum += n
	}
	// The default radius is the diagonal, which it must exceed: 4 + 1 cells at 1 and
	// less, as the diagonal cells are exactly that far, give or take a bit.
	if sum != 5 && sum != 9 {
		t.Errorf("the default radius reached %d cells", sum)
	}
}

func TestKeepAndValue(t *testing.T) {
	ctx := context.Background()
	p := points(0, 0, 1, 0, 0, 2)
	p.Classification[1] = 2
	g, err := Build(ctx, p, Spec{Resolution: 1, Bin: true, Keep: func(p *las.Points, i int) bool { return p.Classification[i] == 2 }})
	if err != nil {
		t.Fatal(err)
	}
	if g.Count[0] != 1 || g.Max[0] != 2 {
		t.Errorf("Keep: count %d, max %v", g.Count[0], g.Max[0])
	}
	if _, err := Build(ctx, p, Spec{Resolution: 1, Keep: func(*las.Points, int) bool { return false }}); err == nil {
		t.Error("nothing kept and no frame was accepted")
	}
	g, err = Build(ctx, p, Spec{Resolution: 1, Bin: true, Value: func(p *las.Points, i int) float64 { return float64(p.Classification[i]) }})
	if err != nil {
		t.Fatal(err)
	}
	if g.Max[0] != 2 || g.Min[0] != 0 {
		t.Errorf("Value: min %v, max %v", g.Min[0], g.Max[0])
	}
}

// A point far from a fixed frame reaches no cell, whatever an int would make of the
// distance: this panicked on amd64, where a huge float converts to the lowest int.
func TestFarAwayPoints(t *testing.T) {
	ctx := context.Background()
	p := points(1, 1, 1)
	p.Scale = [3]float64{1e300, 1e300, 1}
	g, err := Build(ctx, p, Spec{Resolution: 1, Frame: &Frame{Width: 5, Height: 5}})
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range g.Count {
		if n != 0 {
			t.Errorf("cell %d: %d points", i, n)
		}
	}
	p = points(-1000000, 1, 1)
	if _, err := Build(ctx, p, Spec{Resolution: 1, Frame: &Frame{Width: 5, Height: 5}}); err != nil {
		t.Error(err)
	}
}

func TestRefuses(t *testing.T) {
	ctx := context.Background()
	p := points(0, 0, 1)
	if _, err := Build(ctx, p, Spec{}); err == nil {
		t.Error("no resolution was accepted")
	}
	if _, err := Build(ctx, las.NewPoints(6, 0, las.XYZ, 0), Spec{Resolution: 1}); err == nil {
		t.Error("no points and no frame was accepted")
	}
	if _, err := New(Spec{Resolution: 1}); err == nil {
		t.Error("New without a frame was accepted")
	}
	if _, err := Build(ctx, las.NewPoints(6, 0, las.Classification, 1), Spec{Resolution: 1}); err == nil {
		t.Error("points without coordinates were accepted")
	}
	if _, err := Build(ctx, points(0, 0, 1, 1e6, 1e6, 1), Spec{Resolution: 1e-6}); err == nil {
		t.Error("a grid of 10^24 cells was accepted")
	}
}

// TestHugeWKT would overflow the stack in geozarr-go's parser, which can't be recovered
// from.
func TestHugeWKT(t *testing.T) {
	f := Frame{Resolution: 1, Width: 1, Height: 1}
	layers := []Layer{{Name: "dem", Values: []float64{1}}}
	if _, err := Dataset(f, layers, strings.Repeat("A[", 32<<20)); err == nil {
		t.Error("no error")
	}
}

func TestTerrain(t *testing.T) {
	ctx := context.Background()
	p := points(0, 0, 10, 0, 0, 25, 1, 0, 12, 1, 0, 12)
	p.Classification = []uint8{2, 5, 5, 5}
	layers, f, err := Terrain(ctx, p, Spec{Resolution: 1, Bin: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.Width != 2 || f.Height != 1 {
		t.Fatalf("frame %+v", f)
	}
	dem, dsm, chm := layers[0].Values, layers[1].Values, layers[2].Values
	if dem[0] != 10 || dsm[0] != 25 || chm[0] != 15 {
		t.Errorf("first cell: dem %v, dsm %v, chm %v", dem[0], dsm[0], chm[0])
	}
	if !math.IsNaN(dem[1]) || dsm[1] != 12 || !math.IsNaN(chm[1]) {
		t.Errorf("second cell, without ground: dem %v, dsm %v, chm %v", dem[1], dsm[1], chm[1])
	}
}

// Points that Keep leaves out are in none of the models, the ground's included.
func TestTerrainKeep(t *testing.T) {
	ctx := context.Background()
	// One cell: ground at 10, a building at 30.
	p := points(0, 0, 10, 0, 0, 30)
	p.Classification = []uint8{2, 6}
	classes := func(cs ...uint8) func(*las.Points, int) bool {
		return func(p *las.Points, i int) bool { return slices.Contains(cs, p.Classification[i]) }
	}
	nan := math.NaN()
	for _, c := range []struct {
		name          string
		keep, ground  func(*las.Points, int) bool
		dem, dsm, chm float64
	}{
		{name: "everything", dem: 10, dsm: 30, chm: 20},
		{name: "ground and buildings", keep: classes(2, 6), dem: 10, dsm: 30, chm: 20},
		{name: "buildings, no ground", keep: classes(6), dem: nan, dsm: 30, chm: nan},
		{name: "buildings as ground", keep: classes(6), ground: classes(6), dem: 30, dsm: 30, chm: 0},
		{name: "the ground alone", keep: classes(2), dem: 10, dsm: 10, chm: 0},
	} {
		layers, _, err := Terrain(ctx, p, Spec{Resolution: 1, Bin: true, Keep: c.keep}, c.ground)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for i, want := range []float64{c.dem, c.dsm, c.chm} {
			got := layers[i].Values[0]
			if got != want && !(math.IsNaN(got) && math.IsNaN(want)) {
				t.Errorf("%s: %s %v, want %v", c.name, layers[i].Name, got, want)
			}
		}
	}
}

func TestWriteZarr(t *testing.T) {
	ctx := context.Background()
	p := points(0, 0, 1, 1, 1, 2)
	g, err := Build(ctx, p, Spec{Resolution: 1, Bin: true})
	if err != nil {
		t.Fatal(err)
	}
	store := zarr.NewMemoryStore()
	const wkt = `GEOGCS["WGS 84",DATUM["WGS_1984",SPHEROID["WGS 84",6378137,298.257223563]],PRIMEM["Greenwich",0],UNIT["degree",0.0174532925199433]]`
	if err := Write(ctx, store, "", g.Frame, g.Layers(), wkt); err != nil {
		t.Fatal(err)
	}
	keys, err := store.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) == 0 {
		t.Error("nothing was written")
	}
	if err := Write(ctx, zarr.NewMemoryStore(), "", g.Frame, g.Layers(), "not wkt"); err == nil {
		t.Error("bad WKT was accepted")
	}
}
