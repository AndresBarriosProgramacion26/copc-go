package gridcog

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	geotiff "github.com/solomonsealed/geotiff-go"
	"github.com/solomonsealed/geotiff-go/cog"
	"github.com/solomonsealed/geotiff-go/geokeys"
	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/grid"
	"github.com/solomonsealed/copc-go/las"
)

const corpusDir = "../consistency/testdata/corpus"

// The grids of TestGrids in consistency, whose answers from writers.gdal are recorded
// there, in this order.
var gridCases = []struct {
	Input      string
	Resolution float64
	Radius     float64
	Bin        bool
}{
	{Input: "terrain_pf7.las", Resolution: 10},
	{Input: "terrain_pf7.las", Resolution: 3.7},
	{Input: "terrain_pf7.las", Resolution: 5, Radius: 12.5},
	{Input: "terrain_pf7.las", Resolution: 5, Bin: true},
	{Input: "terrain_pf6.las", Resolution: 8},
	{Input: "terrain_pf8.las", Resolution: 2.5, Bin: true},
	{Input: "pf3_chunked.las", Resolution: 4},
	{Input: "pf1_gps.laszip.laz", Resolution: 2.5, Bin: true},
	{Input: "pf6_chunked.c100.laszip344.laz", Resolution: 1},
	{Input: "pf0_one.las", Resolution: 1},
}

var bandNames = []string{"min", "max", "mean", "count"}

// answer is what writers.gdal made of a grid.
type answer struct {
	Width     int               `json:"width"`
	Height    int               `json:"height"`
	Transform [6]float64        `json:"transform"`
	Bands     map[string]string `json:"bands"`
}

func floatsOf(t *testing.T, s string) []float64 {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]float64, len(b)/8)
	for i := range out {
		out[i] = math.Float64frombits(binary.LittleEndian.Uint64(b[8*i:]))
	}
	return out
}

func recordedAnswers(t *testing.T) []answer {
	t.Helper()
	raw, err := os.ReadFile("../consistency/testdata/grids.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var answers []answer
	if err := json.NewDecoder(gz).Decode(&answers); err != nil {
		t.Fatal(err)
	}
	if len(answers) != len(gridCases) {
		t.Fatalf("%d recorded answers for %d cases", len(answers), len(gridCases))
	}
	return answers
}

// sameBits compares floats bit for bit.
func sameBits(a, b []float64) (int, bool) {
	if len(a) != len(b) {
		return -1, false
	}
	for i := range a {
		if math.Float64bits(a[i]) != math.Float64bits(b[i]) {
			return i, false
		}
	}
	return 0, true
}

// writeFile writes a COG in dir, and returns its name.
func writeFile(t *testing.T, dir, name string, f grid.Frame, layers []grid.Layer, wkt string) string {
	t.Helper()
	file, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := Write(context.Background(), cog.NewFileOutput(file), f, layers, wkt); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return name
}

// readBack opens a COG, requires it to validate, and returns its image and its bands.
func readBack(t *testing.T, dir, name string) (*geotiff.Image, [][]float64) {
	t.Helper()
	ctx := context.Background()
	st := zarr.NewLocalStoreReadOnly(dir)
	report, err := cog.Validate(ctx, st, name, &cog.ValidateOptions{Full: true})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if !report.Valid() {
		t.Errorf("%s: not a valid COG: %v", name, report.Errors)
	}
	if len(report.Warnings) > 0 {
		t.Errorf("%s: warnings: %v", name, report.Warnings)
	}
	f, err := geotiff.Open(ctx, st, name, nil)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return f.Main(), readImage(t, f.Main())
}

func readImage(t *testing.T, img *geotiff.Image) [][]float64 {
	t.Helper()
	a, err := img.Read(context.Background(), geotiff.Window{Width: img.Width(), Height: img.Height()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	values, err := a.Float64s()
	if err != nil {
		t.Fatal(err)
	}
	bands := make([][]float64, img.Bands())
	n := img.Width() * img.Height()
	for b := range bands {
		bands[b] = values[b*n : (b+1)*n]
	}
	return bands
}

// oracleAnswer is what rasterio, rioxarray and rio-cogeo see in a file.
type oracleAnswer struct {
	Driver       string     `json:"driver"`
	Width        int        `json:"width"`
	Height       int        `json:"height"`
	DTypes       []string   `json:"dtypes"`
	NoData       *float64   `json:"nodata"`
	Descriptions []string   `json:"descriptions"`
	Transform    [6]float64 `json:"transform"`
	EPSG         *int       `json:"epsg"`
	WKT          string     `json:"wkt"`
	Layout       string     `json:"layout"`
	Compression  string     `json:"compression"`
	AreaOrPoint  string     `json:"area_or_point"`
	Blocks       [][]int    `json:"blocks"`
	Overviews    []int      `json:"overviews"`
	Bands        []string   `json:"bands"`
	CRSSame      *bool      `json:"crs_same"`
	Levels       []struct {
		Width  int      `json:"width"`
		Height int      `json:"height"`
		Bands  []string `json:"bands"`
	} `json:"levels"`
	GDALLevels []struct {
		Width  int      `json:"width"`
		Height int      `json:"height"`
		Bands  []string `json:"bands"`
	} `json:"gdal_levels"`
	Rioxarray *struct {
		Shape     []int      `json:"shape"`
		Transform [6]float64 `json:"transform"`
		EPSG      *int       `json:"epsg"`
		LongName  any        `json:"long_name"`
		Values    string     `json:"values"`
	} `json:"rioxarray"`
	CogValidate *struct {
		Valid    bool     `json:"valid"`
		Errors   []string `json:"errors"`
		Warnings []string `json:"warnings"`
	} `json:"cog_validate"`
}

// interpreter returns the Python an environment variable names, relative to the
// repository's root.
func interpreter(env string) string {
	py := os.Getenv(env)
	if py != "" && !filepath.IsAbs(py) {
		if abs, err := filepath.Abs(filepath.Join("..", py)); err == nil {
			return abs
		}
	}
	return py
}

// askOracle asks cog_oracle.py about a file, if there is an interpreter for it.
func askOracle(t *testing.T, path, wkt string) *oracleAnswer {
	t.Helper()
	py := interpreter("COPC_RASTER_PYTHON")
	if py == "" {
		return nil
	}
	args := []string{"-I", "cog_oracle.py", path}
	if wkt != "" {
		args = append(args, wkt)
	}
	out, err := exec.Command(py, args...).Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("cog_oracle.py %s: %v\n%s", path, err, stderr)
	}
	var a oracleAnswer
	if err := json.Unmarshal(out, &a); err != nil {
		t.Fatal(err)
	}
	return &a
}

// checkOracle holds what the oracle saw to what a file should be.
func checkOracle(t *testing.T, a *oracleAnswer, f grid.Frame, names []string, want [][]float64) {
	t.Helper()
	if a == nil {
		return
	}
	if a.Driver != "GTiff" || a.Layout != "COG" {
		t.Errorf("driver %q with layout %q", a.Driver, a.Layout)
	}
	if a.Width != f.Width || a.Height != f.Height {
		t.Errorf("%d by %d cells, want %d by %d", a.Width, a.Height, f.Width, f.Height)
	}
	if a.WKT != "" && a.AreaOrPoint != "Area" {
		t.Errorf("AREA_OR_POINT %q", a.AreaOrPoint)
	}
	if a.NoData == nil || *a.NoData != NoData {
		t.Errorf("nodata %v", a.NoData)
	}
	for i, d := range a.DTypes {
		if d != "float64" {
			t.Errorf("band %d is %s", i, d)
		}
	}
	if strings.Join(a.Descriptions, ",") != strings.Join(names, ",") {
		t.Errorf("descriptions %v, want %v", a.Descriptions, names)
	}
	tr := f.Transform()
	for k := range tr {
		if math.Abs(a.Transform[k]-tr[k]) > 1e-9 {
			t.Errorf("transform %v, want %v", a.Transform, tr)
			break
		}
	}
	if len(a.Bands) != len(want) {
		t.Fatalf("%d bands, want %d", len(a.Bands), len(want))
	}
	for b := range want {
		if i, same := sameBits(floatsOf(t, a.Bands[b]), want[b]); !same {
			t.Errorf("band %s differs in rasterio at cell %d", names[b], i)
		}
	}
	if r := a.Rioxarray; r != nil {
		if len(r.Shape) != 3 || r.Shape[0] != len(want) || r.Shape[1] != f.Height || r.Shape[2] != f.Width {
			t.Errorf("rioxarray: shape %v", r.Shape)
		}
		for k := range tr {
			if math.Abs(r.Transform[k]-tr[k]) > 1e-9 {
				t.Errorf("rioxarray: transform %v, want %v", r.Transform, tr)
				break
			}
		}
		// Opened masked, nodata becomes NaN.
		values := floatsOf(t, r.Values)
		n := f.Width * f.Height
		for b := range want {
			for i, w := range want[b] {
				g := values[b*n+i]
				if w == NoData && !math.IsNaN(g) || w != NoData && g != w {
					t.Fatalf("rioxarray: band %s, cell %d is %v, want %v", names[b], i, g, w)
				}
			}
		}
	}
	if v := a.CogValidate; v != nil && (!v.Valid || len(v.Errors) > 0 || len(v.Warnings) > 0) {
		t.Errorf("rio-cogeo: %+v", v)
	}
}

// oracleTools says what compared a file, for the test's log.
func oracleTools(a *oracleAnswer) string {
	if a == nil {
		return "geotiff-go"
	}
	tools := []string{"geotiff-go", "rasterio"}
	if a.Rioxarray != nil {
		tools = append(tools, "rioxarray")
	}
	if a.CogValidate != nil {
		tools = append(tools, "rio-cogeo")
	}
	return strings.Join(tools, ", ")
}

// frameOf returns the grid's frame, the transform checked against writers.gdal's.
func checkFrame(t *testing.T, what string, g *grid.Grid, a answer) {
	t.Helper()
	if g.Width != a.Width || g.Height != a.Height {
		t.Fatalf("%s: %d by %d cells, PDAL %d by %d", what, g.Width, g.Height, a.Width, a.Height)
	}
	tr := g.Transform()
	for k := range tr {
		if math.Abs(tr[k]-a.Transform[k]) > 1e-9 {
			t.Errorf("%s: transform %v, PDAL %v", what, tr, a.Transform)
			break
		}
	}
}

// TestPixelsOfWritersGDAL writes the grids consistency compares with writers.gdal as
// COGs: their pixels are writers.gdal's, nodata included, bit for bit.
func TestPixelsOfWritersGDAL(t *testing.T) {
	ctx := context.Background()
	answers := recordedAnswers(t)
	store := zarr.NewLocalStoreReadOnly(corpusDir)
	dir := t.TempDir()
	tools := ""
	var cells int
	for i, c := range gridCases {
		what := fmt.Sprintf("%s at %v", c.Input, c.Resolution)
		r, err := copc.OpenLAZ(ctx, store, c.Input, nil)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		p, err := r.ReadAll(ctx, las.XYZ)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		g, err := grid.Build(ctx, p, grid.Spec{Resolution: c.Resolution, Radius: c.Radius, Bin: c.Bin})
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		a := answers[i]
		checkFrame(t, what, g, a)
		want := make([][]float64, len(bandNames))
		for b, name := range bandNames {
			want[b] = floatsOf(t, a.Bands[name])
		}

		name := writeFile(t, dir, fmt.Sprintf("%d.tif", i), g.Frame, g.Layers(), "")
		img, bands := readBack(t, dir, name)
		if nd, ok := img.NoData(); !ok || nd != NoData {
			t.Errorf("%s: nodata %v, %v", what, nd, ok)
		}
		for b := range want {
			if img.Description(b) != bandNames[b] {
				t.Errorf("%s: band %d is %q", what, b, img.Description(b))
			}
			if at, same := sameBits(bands[b], want[b]); !same {
				t.Errorf("%s: band %s differs from writers.gdal's at cell %d: %v, want %v (%d by %d)", what, bandNames[b], at, bands[b][at], want[b][at], g.Width, g.Height)
			}
		}
		o := askOracle(t, filepath.Join(dir, name), "")
		checkOracle(t, o, g.Frame, bandNames, want)
		tools = oracleTools(o)
		cells += g.Width * g.Height
	}
	t.Logf("%d grids, %d cells, read by %s: every pixel equal to writers.gdal's", len(gridCases), cells, tools)
}

// surface makes a frame large enough for overviews, with a hole and an edge of no
// data, not a multiple of the tile size.
func surface() (grid.Frame, []grid.Layer) {
	f := grid.Frame{OriginX: 500000, OriginY: 4100000, Resolution: 2, Width: 1433, Height: 1127}
	values := make([]float64, f.Width*f.Height)
	counts := make([]uint32, f.Width*f.Height)
	for row := range f.Height {
		for col := range f.Width {
			i := row*f.Width + col
			dx, dy := float64(col-700), float64(row-500)
			if dx*dx+dy*dy < 150*150 || col < 40 {
				values[i] = math.NaN()
				continue
			}
			values[i] = 100 + 40*math.Sin(float64(col)/90)*math.Cos(float64(row)/70) + float64(col%7)/8
			counts[i] = uint32(1 + (col+row)%5)
		}
	}
	return f, []grid.Layer{{Name: "dem", Values: values}, {Name: "count", Counts: counts}}
}

// TestOverviews writes a grid large enough to have overviews: GDAL reads them, and each
// holds the average of the cells with data under it.
func TestOverviews(t *testing.T) {
	ctx := context.Background()
	f, layers := surface()
	dir := t.TempDir()
	const wkt = terrainWKT
	name := writeFile(t, dir, "surface.tif", f, layers, wkt)
	img, bands := readBack(t, dir, name)

	want := make([][]float64, len(layers))
	for b, l := range layers {
		want[b] = make([]float64, f.Width*f.Height)
		for i := range want[b] {
			switch {
			case l.Counts != nil:
				want[b][i] = float64(l.Counts[i])
			case math.IsNaN(l.Values[i]):
				want[b][i] = NoData
			default:
				want[b][i] = l.Values[i]
			}
		}
		if at, same := sameBits(bands[b], want[b]); !same {
			t.Errorf("band %s differs at cell %d", l.Name, at)
		}
	}
	if w, h := img.TileSize(); w != 512 || h != 512 {
		t.Errorf("tiles of %d by %d", w, h)
	}

	st := zarr.NewLocalStoreReadOnly(dir)
	file, err := geotiff.Open(ctx, st, name, nil)
	if err != nil {
		t.Fatal(err)
	}
	overviews := file.Overviews(file.Main())
	if len(overviews) != 2 {
		t.Fatalf("%d overviews, want 2", len(overviews))
	}
	first := readImage(t, overviews[0])
	w0, h0 := overviews[0].Width(), overviews[0].Height()
	if w0 != f.Width/2 || h0 != f.Height/2 {
		t.Errorf("the first overview has %d by %d cells", w0, h0)
	}
	// With an odd width the cells under one aren't exactly two: this allows for one more
	// on each side. GDAL's COG driver decides what they are, below.
	fx, fy := float64(f.Width)/float64(w0), float64(f.Height)/float64(h0)
	var withData, without int
	for row := range h0 {
		for col := range w0 {
			low, high := math.Inf(1), math.Inf(-1)
			for y := max(0, int(float64(row)*fy)-1); y < min(f.Height, int(float64(row+1)*fy)+2); y++ {
				for x := max(0, int(float64(col)*fx)-1); x < min(f.Width, int(float64(col+1)*fx)+2); x++ {
					if v := want[0][y*f.Width+x]; v != NoData {
						low, high = min(low, v), max(high, v)
					}
				}
			}
			got := first[0][row*w0+col]
			switch {
			case got == NoData:
				without++
			case got < low-1e-9 || got > high+1e-9:
				t.Fatalf("overview cell %d,%d is %v, the cells around it %v to %v", col, row, got, low, high)
			default:
				withData++
			}
		}
	}
	if withData == 0 || without == 0 {
		t.Errorf("the overview has %d cells with data and %d without", withData, without)
	}

	o := askOracle(t, filepath.Join(dir, name), wkt)
	checkOracle(t, o, f, []string{"dem", "count"}, want)
	if o != nil {
		if len(o.Overviews) != 2 || o.Overviews[0] != 2 || o.Overviews[1] != 4 {
			t.Errorf("GDAL sees overviews %v", o.Overviews)
		}
		for level, l := range o.Levels {
			got := readImage(t, overviews[level])
			for b := range got {
				if at, same := sameBits(floatsOf(t, l.Bands[b]), got[b]); !same {
					t.Errorf("overview %d band %d differs in GDAL at cell %d", level, b, at)
				}
			}
			// GDAL's arm64 wheels fuse their averaging, so the last bits can differ.
			if level >= len(o.GDALLevels) {
				t.Fatalf("GDAL's COG driver makes %d overviews, here %d", len(o.GDALLevels), len(o.Levels))
			}
			g := o.GDALLevels[level]
			if g.Width != l.Width || g.Height != l.Height {
				t.Errorf("overview %d: %d by %d cells, GDAL's COG driver makes %d by %d", level, l.Width, l.Height, g.Width, g.Height)
				continue
			}
			for b := range got {
				for i, v := range floatsOf(t, g.Bands[b]) {
					if math.Abs(v-got[b][i]) > 1e-9 {
						t.Errorf("overview %d band %d cell %d,%d is %v, GDAL's COG driver makes %v", level, b, i%g.Width, i/g.Width, got[b][i], v)
						break
					}
				}
			}
		}
		if o.CRSSame == nil || !*o.CRSSame {
			t.Errorf("GDAL reads the CRS as %s", o.WKT)
		}
		if o.EPSG == nil || *o.EPSG != 26910 {
			t.Errorf("EPSG %v", o.EPSG)
		}
		if o.Compression != "deflate" {
			t.Errorf("compression %q", o.Compression)
		}
	}
	t.Logf("a grid of %d by %d cells with overviews, read by %s", f.Width, f.Height, oracleTools(o))
}

// TestTerrain writes a DEM, a surface and a canopy height model of a corpus file, with
// the CRS of its WKT record.
func TestTerrain(t *testing.T) {
	ctx := context.Background()
	r, err := copc.OpenLAZ(ctx, zarr.NewLocalStoreReadOnly(corpusDir), "terrain_pf7.copc.laz", nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.ReadAll(ctx, las.XYZ|las.Classification)
	if err != nil {
		t.Fatal(err)
	}
	layers, frame, err := grid.Terrain(ctx, p, grid.Spec{Resolution: 5, Bin: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wkt := r.CRS()
	if wkt == "" {
		t.Fatal("no WKT")
	}
	dir := t.TempDir()
	name := writeFile(t, dir, "terrain.tif", frame, layers, wkt)
	img, bands := readBack(t, dir, name)
	if code, ok := img.EPSG(); !ok || code != 26910 {
		t.Errorf("EPSG %d, %v", code, ok)
	}
	want := make([][]float64, len(layers))
	names := make([]string, len(layers))
	for b, l := range layers {
		names[b] = l.Name
		want[b] = make([]float64, len(l.Values))
		for i, v := range l.Values {
			if math.IsNaN(v) {
				v = NoData
			}
			want[b][i] = v
		}
		if at, same := sameBits(bands[b], want[b]); !same {
			t.Errorf("band %s differs at cell %d", l.Name, at)
		}
	}
	o := askOracle(t, filepath.Join(dir, name), wkt)
	checkOracle(t, o, frame, names, want)
	if o != nil {
		if o.EPSG == nil || *o.EPSG != 26910 {
			t.Errorf("rasterio: EPSG %v", o.EPSG)
		}
		if o.CRSSame == nil || !*o.CRSSame {
			t.Errorf("GDAL reads the CRS as %s", o.WKT)
		}
		if r := o.Rioxarray; r != nil && (r.EPSG == nil || *r.EPSG != 26910) {
			t.Errorf("rioxarray: EPSG %v", r.EPSG)
		}
	}
	t.Logf("a DEM, DSM and CHM with EPSG:26910, read by %s", oracleTools(o))
}

const terrainWKT = `PROJCS["NAD83 / UTM zone 10N",GEOGCS["NAD83",DATUM["North_American_Datum_1983",SPHEROID["GRS 1980",6378137,298.257222101,AUTHORITY["EPSG","7019"]],AUTHORITY["EPSG","6269"]],PRIMEM["Greenwich",0,AUTHORITY["EPSG","8901"]],UNIT["degree",0.0174532925199433,AUTHORITY["EPSG","9122"]],AUTHORITY["EPSG","4269"]],PROJECTION["Transverse_Mercator"],PARAMETER["latitude_of_origin",0],PARAMETER["central_meridian",-123],PARAMETER["scale_factor",0.9996],PARAMETER["false_easting",500000],PARAMETER["false_northing",0],UNIT["metre",1,AUTHORITY["EPSG","9001"]],AXIS["Easting",EAST],AXIS["Northing",NORTH],AUTHORITY["EPSG","26910"]]`

// The CRS of the public Autzen file and of a 3DEP tile, whose vertical parts matter:
// they say what the values mean.
const (
	autzenWKT = `COMPD_CS["NAD83 / Oregon GIC Lambert (ft) + NAVD88 height (ftUS)",PROJCS["NAD83 / Oregon GIC Lambert (ft)",GEOGCS["NAD83",DATUM["North_American_Datum_1983",SPHEROID["GRS 1980",6378137,298.257222101,AUTHORITY["EPSG","7019"]],AUTHORITY["EPSG","6269"]],PRIMEM["Greenwich",0,AUTHORITY["EPSG","8901"]],UNIT["degree",0.0174532925199433,AUTHORITY["EPSG","9122"]],AUTHORITY["EPSG","4269"]],PROJECTION["Lambert_Conformal_Conic_2SP"],PARAMETER["latitude_of_origin",41.75],PARAMETER["central_meridian",-120.5],PARAMETER["standard_parallel_1",43],PARAMETER["standard_parallel_2",45.5],PARAMETER["false_easting",1312335.958],PARAMETER["false_northing",0],UNIT["foot",0.3048,AUTHORITY["EPSG","9002"]],AXIS["Easting",EAST],AXIS["Northing",NORTH],AUTHORITY["EPSG","2992"]],VERT_CS["NAVD88 height (ftUS)",VERT_DATUM["North American Vertical Datum 1988",2005,AUTHORITY["EPSG","5103"]],UNIT["US survey foot",0.304800609601219,AUTHORITY["EPSG","9003"]],AXIS["Gravity-related height",UP],AUTHORITY["EPSG","6360"]]]`
	utmWKT    = `COMPD_CS["NAD83 / UTM zone 10N + NAVD88 height",` + terrainWKT + `,VERT_CS["NAVD88 height",VERT_DATUM["North American Vertical Datum 1988",2005,AUTHORITY["EPSG","5103"]],UNIT["metre",1,AUTHORITY["EPSG","9001"]],AXIS["Gravity-related height",UP],AUTHORITY["EPSG","5703"]]]`
	utmWKT2   = `COMPOUNDCRS["NAD83 / UTM zone 10N + NAVD88 height",PROJCRS["NAD83 / UTM zone 10N",BASEGEOGCRS["NAD83",DATUM["North American Datum 1983",ELLIPSOID["GRS 1980",6378137,298.257222101,LENGTHUNIT["metre",1]]],PRIMEM["Greenwich",0,ANGLEUNIT["degree",0.0174532925199433]],ID["EPSG",4269]],CONVERSION["UTM zone 10N",METHOD["Transverse Mercator",ID["EPSG",9807]],PARAMETER["Latitude of natural origin",0,ANGLEUNIT["degree",0.0174532925199433],ID["EPSG",8801]],PARAMETER["Longitude of natural origin",-123,ANGLEUNIT["degree",0.0174532925199433],ID["EPSG",8802]],PARAMETER["Scale factor at natural origin",0.9996,SCALEUNIT["unity",1],ID["EPSG",8805]],PARAMETER["False easting",500000,LENGTHUNIT["metre",1],ID["EPSG",8806]],PARAMETER["False northing",0,LENGTHUNIT["metre",1],ID["EPSG",8807]]],CS[Cartesian,2],AXIS["easting",east,ORDER[1],LENGTHUNIT["metre",1]],AXIS["northing",north,ORDER[2],LENGTHUNIT["metre",1]],ID["EPSG",26910]],VERTCRS["NAVD88 height",VDATUM["North American Vertical Datum 1988"],CS[vertical,1],AXIS["gravity-related height",up,LENGTHUNIT["metre",1]],ID["EPSG",5703]]]`
)

// keysOf prints a file's GeoKeys.
func keysOf(d *geokeys.Directory) string {
	out := []string{fmt.Sprintf("%d.%d.%d", d.Version, d.Revision, d.Minor)}
	for _, k := range d.Keys {
		if k.IsASCII {
			out = append(out, fmt.Sprintf("%d=%s", k.ID, k.ASCII))
		} else {
			out = append(out, fmt.Sprintf("%d=%d", k.ID, k.Short[0]))
		}
	}
	return strings.Join(out, " ")
}

// TestCRSKeys writes coordinate reference systems as real files have them, with a height
// system: keys holds what GDAL 3.12 writes for each, unless GDALDiffers says otherwise.
func TestCRSKeys(t *testing.T) {
	f := grid.Frame{OriginX: 637000, OriginY: 851000, Resolution: 1, Width: 3, Height: 2}
	layers := []grid.Layer{{Name: "dem", Values: []float64{1, 2, 3, 4, math.NaN(), 6}}}
	dir := t.TempDir()
	const (
		geographic = `GEOGCS["NAD83",DATUM["North_American_Datum_1983",SPHEROID["GRS 1980",6378137,298.257222101,AUTHORITY["EPSG","7019"]],AUTHORITY["EPSG","6269"]],PRIMEM["Greenwich",0,AUTHORITY["EPSG","8901"]],UNIT["degree",0.0174532925199433,AUTHORITY["EPSG","9122"]],AUTHORITY["EPSG","4269"]]`
		navd88     = `VERT_CS["NAVD88 height",VERT_DATUM["North American Vertical Datum 1988",2005,AUTHORITY["EPSG","5103"]],UNIT["metre",1,AUTHORITY["EPSG","9001"]],AXIS["Gravity-related height",UP],AUTHORITY["EPSG","5703"]]`
	)
	for _, c := range []struct {
		name, wkt, keys string
		gdalDiffers     bool // GDAL finds a code in PROJ's database, where this has none
	}{
		{name: "plain", wkt: terrainWKT, keys: "1.1.0 1024=1 1025=1 1026=NAD83 / UTM zone 10N 2049=NAD83 2054=9102 3072=26910 3076=9001"},
		{name: "autzen", wkt: autzenWKT, keys: "1.1.1 1024=1 1025=1 1026=NAD83 / Oregon GIC Lambert (ft) + NAVD88 height (ftUS) 3072=2992 4096=6360"},
		{name: "utm", wkt: utmWKT, keys: "1.1.1 1024=1 1025=1 1026=NAD83 / UTM zone 10N + NAVD88 height 3072=26910 4096=5703"},
		{name: "wkt2", wkt: utmWKT2, keys: "1.1.1 1024=1 1025=1 1026=NAD83 / UTM zone 10N + NAVD88 height 3072=26910 4096=5703"},
		{name: "geographic", wkt: `COMPD_CS["NAD83 + NAVD88 height",` + geographic + `,` + navd88 + `]`, keys: "1.1.1 1024=2 1025=1 1026=NAD83 + NAVD88 height 2048=4269 4096=5703"},
		{
			name:        "metres without a code",
			wkt:         `COMPD_CS["UTM + a height",` + terrainWKT + `,VERT_CS["NAVD88 - Geoid12B (Meters)",VERT_DATUM["North American Vertical Datum 1988",2005,AUTHORITY["EPSG","5103"]],UNIT["metre",1],AXIS["Gravity-related height",UP]]]`,
			keys:        "1.1.1 1024=1 1025=1 1026=UTM + a height 3072=26910 4096=32767 4097=NAVD88 - Geoid12B (Meters) 4098=5103 4099=9001",
			gdalDiffers: true,
		},
		{
			name:        "feet without a code",
			wkt:         `COMPD_CS["UTM + a height",` + terrainWKT + `,VERT_CS["NAVD88 (US Feet)",VERT_DATUM["North American Vertical Datum 1988",2005],UNIT["US survey foot",0.304800609601219],AXIS["Gravity-related height",UP]]]`,
			keys:        "1.1.1 1024=1 1025=1 1026=UTM + a height 3072=26910 4096=32767 4097=NAVD88 (US Feet) 4099=9003",
			gdalDiffers: true,
		},
	} {
		name := writeFile(t, dir, c.name+".tif", f, layers, c.wkt)
		img, _ := readBack(t, dir, name)
		if got := keysOf(img.GeoKeys()); got != c.keys {
			t.Errorf("%s: keys %s\nwant %s", c.name, got, c.keys)
		}
		o := askOracle(t, filepath.Join(dir, name), c.wkt)
		if o == nil {
			continue
		}
		if !c.gdalDiffers && (o.CRSSame == nil || !*o.CRSSame) {
			t.Errorf("%s: GDAL reads the CRS as %s", c.name, o.WKT)
		}
		if c.gdalDiffers {
			t.Logf("%s: GDAL reads %s", c.name, o.WKT)
			if !strings.Contains(o.WKT, `AUTHORITY["EPSG","26910"]`) || !strings.Contains(o.WKT, "VERT_CS[") {
				t.Errorf("%s: GDAL reads the CRS as %s", c.name, o.WKT)
			}
		}
	}
}

// TestRefuses covers what can't be written.
func TestRefuses(t *testing.T) {
	f := grid.Frame{Resolution: 1, Width: 2, Height: 2}
	good := []grid.Layer{{Name: "dem", Values: make([]float64, 4)}}
	noCode := `PROJCS["unnamed",GEOGCS["NAD83",DATUM["North_American_Datum_1983",SPHEROID["GRS 1980",6378137,298.257222101]],PRIMEM["Greenwich",0],UNIT["degree",0.0174532925199433]],PROJECTION["Transverse_Mercator"],PARAMETER["latitude_of_origin",0],PARAMETER["central_meridian",-123],PARAMETER["scale_factor",0.9996],PARAMETER["false_easting",500000],PARAMETER["false_northing",0],UNIT["metre",1]]`
	for _, c := range []struct {
		name   string
		frame  grid.Frame
		layers []grid.Layer
		wkt    string
	}{
		{"no layers", f, nil, ""},
		{"an empty frame", grid.Frame{Resolution: 1}, good, ""},
		{"a layer of the wrong size", f, []grid.Layer{{Name: "dem", Values: make([]float64, 3)}}, ""},
		{"counts of the wrong size", f, []grid.Layer{{Name: "count", Counts: make([]uint32, 5)}}, ""},
		{"a WKT without a code", f, good, noCode},
		{"text that is no WKT", f, good, "EPSG:26910"},
		{"a compound without a horizontal part", f, good, `COMPD_CS["height",VERT_CS["NAVD88 height",AUTHORITY["EPSG","5703"]]]`},
		{"text after the WKT", f, good, terrainWKT + "]"},
		{"a WKT that ends too soon", f, good, terrainWKT[:40]},
		{"a WKT nested beyond reason", f, good, strings.Repeat("A[", 1<<22)},
	} {
		var out cog.Buffer
		if err := Write(context.Background(), &out, c.frame, c.layers, c.wkt); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}
	if _, err := Spec(f, good, noCode); !errors.Is(err, ErrNoCode) {
		t.Errorf("a WKT without a code: %v", err)
	}
	// A caller who knows the code of a WKT without one says so.
	spec, err := Spec(f, good, "")
	if err != nil {
		t.Fatal(err)
	}
	spec.EPSG = 26910
	var out cog.Buffer
	if err := cog.Write(context.Background(), &out, spec, Source(f, good)); err != nil {
		t.Error(err)
	}
}

// TestAutzen compares a whole public file with writers.gdal, live: min, max, mean and
// count of Autzen's 10.7 million points, in the file's order, on either side.
func TestAutzen(t *testing.T) {
	py := interpreter("COPC_PYTHON")
	const dirIn, key = "../consistency/out/public", "autzen-classified.copc.laz"
	if os.Getenv("COPC_PUBLIC_LIVE") == "" || py == "" {
		t.Skip("set COPC_PUBLIC_LIVE and COPC_PYTHON")
	}
	path, err := filepath.Abs(filepath.Join(dirIn, key))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Skip(err)
	}
	const resolution = 4
	ctx := context.Background()
	r, err := copc.OpenLAZ(ctx, zarr.NewLocalStoreReadOnly(dirIn), key, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.ReadAll(ctx, las.XYZ)
	if err != nil {
		t.Fatal(err)
	}
	g, err := grid.Build(ctx, p, grid.Spec{Resolution: resolution})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := writeFile(t, dir, "autzen.tif", g.Frame, g.Layers(), r.CRS())
	img, bands := readBack(t, dir, name)

	cmd := exec.Command(py, "-I", "../consistency/oracle.py")
	cmd.Stderr = os.Stderr
	req, err := json.Marshal(map[string]any{"op": "gdal_grid", "path": path, "resolution": resolution, "stats": bandNames})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = strings.NewReader(string(req) + "\n" + `{"op":"exit"}` + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		OK    *answer `json:"ok"`
		Error string  `json:"error"`
	}
	if err := json.NewDecoder(bytes.NewReader(out)).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK == nil {
		t.Fatal(resp.Error)
	}
	checkFrame(t, key, g, *resp.OK)
	want := make([][]float64, len(bandNames))
	for b, band := range bandNames {
		want[b] = floatsOf(t, resp.OK.Bands[band])
		if at, same := sameBits(bands[b], want[b]); !same {
			t.Errorf("band %s differs from writers.gdal's at cell %d: %v, want %v", band, at, bands[b][at], want[b][at])
		}
	}
	o := askOracle(t, filepath.Join(dir, name), r.CRS())
	checkOracle(t, o, g.Frame, bandNames, want)
	if o != nil && (o.CRSSame == nil || !*o.CRSSame) {
		t.Errorf("GDAL reads the CRS as %s", o.WKT)
	}
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	overviews, _ := geotiff.Open(ctx, zarr.NewLocalStoreReadOnly(dir), name, nil)
	t.Logf("%s: %d by %d cells, %d overviews, %.1f MB, read by %s: every pixel equal to writers.gdal's", key, img.Width(), img.Height(), len(overviews.Overviews(overviews.Main())), float64(info.Size())/1e6, oracleTools(o))
}
