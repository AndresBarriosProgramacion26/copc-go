package consistency

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	geozarr "github.com/solomonsealed/geozarr-go"
	"github.com/solomonsealed/geozarr-go/icechunksrc"
	icechunk "github.com/solomonsealed/icechunk-go"
	"github.com/solomonsealed/icechunk-go/storage"
	zarr "github.com/solomonsealed/zarr-go"

	"github.com/solomonsealed/copc-go/grid"
	"github.com/solomonsealed/copc-go/las"
)

// gridCase is a call of writers.gdal.
type gridCase struct {
	Input      string  `json:"input"`
	Resolution float64 `json:"resolution"`
	Radius     float64 `json:"radius,omitempty"`
	Bin        bool    `json:"bin,omitempty"`
}

var gridCases = []gridCase{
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

var gridStats = []string{"min", "max", "mean", "count"}

// gridAnswer is what writers.gdal made.
type gridAnswer struct {
	Width     int               `json:"width"`
	Height    int               `json:"height"`
	Transform [6]float64        `json:"transform"`
	Bands     map[string]string `json:"bands"`
}

const gridAnswers = "testdata/grids.json.gz"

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

// loadGridAnswers returns the recorded answers, or asks PDAL with -copc.record or
// when live.
func loadGridAnswers(t *testing.T) []gridAnswer {
	t.Helper()
	if pythonPath() != "" {
		o := pythonOracle(t)
		answers := make([]gridAnswer, len(gridCases))
		for i, c := range gridCases {
			abs, err := filepath.Abs(filepath.Join(*corpusDir, c.Input))
			if err != nil {
				t.Fatal(err)
			}
			req := map[string]any{"path": abs, "resolution": c.Resolution, "stats": gridStats}
			if c.Radius > 0 {
				req["radius"] = c.Radius
			}
			if c.Bin {
				req["bin"] = true
			}
			if err := o.call("gdal_grid", req, &answers[i]); err != nil {
				t.Fatalf("%+v: %v", c, err)
			}
		}
		if *recordFlag {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			if err := json.NewEncoder(gz).Encode(answers); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(gridAnswers, buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return answers
	}
	raw, err := os.ReadFile(gridAnswers)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var answers []gridAnswer
	if err := json.NewDecoder(gz).Decode(&answers); err != nil {
		t.Fatal(err)
	}
	return answers
}

// compareBand compares a band with writers.gdal's: the same cells have values, and the
// values agree. Exact counts every value equal to the last bit, Close those that differ
// by a few units in the last place.
func compareBand(t *testing.T, what string, got, want []float64) (exact, close int) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: %d cells, want %d", what, len(got), len(want))
		return 0, 0
	}
	for i := range got {
		g, w := got[i], want[i]
		if w == -9999 {
			w = math.NaN()
		}
		switch {
		case math.IsNaN(g) && math.IsNaN(w), g == w:
			exact++
		case math.IsNaN(g) || math.IsNaN(w):
			t.Errorf("%s: cell %d is %v, want %v", what, i, g, w)
			return exact, close
		default:
			d := int64(math.Float64bits(g)) - int64(math.Float64bits(w))
			if d < 0 {
				d = -d
			}
			if d > 4 {
				t.Errorf("%s: cell %d is %v, want %v", what, i, g, w)
				return exact, close
			}
			close++
		}
	}
	return exact, close
}

// TestGrids compares grids with what PDAL's writers.gdal makes of the same points, in
// the same order.
func TestGrids(t *testing.T) {
	ctx := context.Background()
	answers := loadGridAnswers(t)
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	var cells, exactTotal, closeTotal int
	for i, c := range gridCases {
		if i >= len(answers) {
			t.Fatal("re-record: the grid cases changed")
		}
		a := answers[i]
		what := fmt.Sprintf("%s at %v", c.Input, c.Resolution)
		_, p, err := readCorpusFile(ctx, store, c.Input, las.XYZ)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		g, err := grid.Build(ctx, p, grid.Spec{Resolution: c.Resolution, Radius: c.Radius, Bin: c.Bin})
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		if g.Width != a.Width || g.Height != a.Height {
			t.Errorf("%s: %d by %d cells, PDAL %d by %d", what, g.Width, g.Height, a.Width, a.Height)
			continue
		}
		tr := g.Transform()
		for k := range tr {
			if !closeFloat(tr[k], a.Transform[k]) && math.Abs(tr[k]-a.Transform[k]) > 1e-9 {
				t.Errorf("%s: transform %v, PDAL %v", what, tr, a.Transform)
				break
			}
		}
		counts := make([]float64, len(g.Count))
		for k, n := range g.Count {
			counts[k] = float64(n)
		}
		// A cell without points counts 0, here and in PDAL.
		if e, cl := compareBand(t, what+": count", counts, floatsOf(t, a.Bands["count"])); cl != 0 {
			t.Errorf("%s: %d counts are not exact (%d are)", what, cl, e)
		}
		for name, band := range map[string][]float64{"min": g.Min, "max": g.Max, "mean": g.Mean} {
			e, cl := compareBand(t, what+": "+name, band, floatsOf(t, a.Bands[name]))
			exactTotal += e
			closeTotal += cl
		}
		cells += len(g.Count)
	}
	report("grids", fmt.Sprintf("%d grids, %d cells: counts equal to writers.gdal's; of min, max and mean values %d equal to the last bit, %d not quite", len(gridCases), cells, exactTotal, closeTotal))
	if closeTotal > 0 {
		t.Errorf("%d values differ from writers.gdal's in the last bits", closeTotal)
	}
}

// rasterAnswer is what xarray and rioxarray see in a dataset.
type rasterAnswer struct {
	Message   string `json:"message"`
	X         string `json:"x"`
	Y         string `json:"y"`
	Variables map[string]struct {
		Dims      []string   `json:"dims"`
		Shape     []int      `json:"shape"`
		Transform [6]float64 `json:"transform"`
		Bounds    [4]float64 `json:"bounds"`
		EPSG      *int       `json:"epsg"`
		Valid     bool       `json:"crs_valid"`
		Values    string     `json:"values"`
	} `json:"variables"`
}

// rasterPython returns the interpreter of requirements-raster.txt, if there is one.
func rasterPython() string {
	py := os.Getenv("COPC_RASTER_PYTHON")
	if py != "" && !filepath.IsAbs(py) {
		if abs, err := filepath.Abs(filepath.Join("..", py)); err == nil {
			return abs
		}
	}
	return py
}

func askRaster(t *testing.T, kind, path string) *rasterAnswer {
	t.Helper()
	out, err := exec.Command(rasterPython(), "-I", "raster_oracle.py", kind, path).Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("raster_oracle.py %s %s: %v\n%s", kind, path, err, stderr)
	}
	var a rasterAnswer
	if err := json.Unmarshal(out, &a); err != nil {
		t.Fatal(err)
	}
	return &a
}

// sameFloats compares floats bit for bit, NaNs included.
func sameFloats(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && !(math.IsNaN(a[i]) && math.IsNaN(b[i])) {
			return false
		}
	}
	return true
}

// TestRasterOutput writes a DEM, a surface and a canopy height model, to Zarr and to
// Icechunk. Live, xarray and rioxarray must open them with the right CRS and transform;
// otherwise geozarr-go, checked against those, reads them.
func TestRasterOutput(t *testing.T) {
	ctx := context.Background()
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	r, p, err := readCorpusFile(ctx, store, "terrain_pf7.copc.laz", las.XYZ|las.Classification)
	if err != nil {
		t.Fatal(err)
	}
	layers, frame, err := grid.Terrain(ctx, p, grid.Spec{Resolution: 5, Bin: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wkt := r.CRS()
	if wkt == "" {
		t.Fatal("no WKT in the corpus's COPC file")
	}
	dir := t.TempDir()

	zpath := filepath.Join(dir, "terrain.zarr")
	if err := grid.Write(ctx, zarr.NewLocalStore(zpath), "", frame, layers, wkt); err != nil {
		t.Fatal(err)
	}
	ipath := filepath.Join(dir, "terrain.icechunk")
	repo, err := icechunk.Create(ctx, storage.NewLocal(ipath), nil)
	if err != nil {
		t.Fatal(err)
	}
	session, err := repo.WritableSession(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	ds, err := grid.Dataset(frame, layers, wkt)
	if err != nil {
		t.Fatal(err)
	}
	if err := icechunksrc.Write(ctx, session, "", ds, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Commit(ctx, "DEM and CHM from COPC", nil); err != nil {
		t.Fatal(err)
	}

	want := frame.Transform()
	check := func(kind, path string) {
		a := askRaster(t, kind, path)
		if kind == "icechunk" && a.Message != "DEM and CHM from COPC" {
			t.Errorf("icechunk: commit %q", a.Message)
		}
		for _, l := range layers {
			v, ok := a.Variables[l.Name]
			if !ok {
				t.Errorf("%s: no variable %q in %v", kind, l.Name, a.Variables)
				continue
			}
			if strings.Join(v.Dims, ",") != "y,x" || v.Shape[0] != frame.Height || v.Shape[1] != frame.Width {
				t.Errorf("%s %s: dims %v, shape %v", kind, l.Name, v.Dims, v.Shape)
			}
			for k := range want {
				if !closeFloat(v.Transform[k], want[k]) && math.Abs(v.Transform[k]-want[k]) > 1e-9 {
					t.Errorf("%s %s: transform %v, want %v", kind, l.Name, v.Transform, want)
					break
				}
			}
			if !v.Valid {
				t.Errorf("%s %s: rioxarray finds no CRS", kind, l.Name)
			} else if v.EPSG == nil || *v.EPSG != 26910 {
				t.Errorf("%s %s: EPSG %v, want 26910", kind, l.Name, v.EPSG)
			}
			if !sameFloats(floatsOf(t, v.Values), l.Values) {
				t.Errorf("%s %s: the values differ", kind, l.Name)
			}
		}
	}
	if rasterPython() != "" {
		check("zarr", zpath)
		check("icechunk", ipath)
		report("rasters", "a DEM, DSM and CHM in Zarr and in Icechunk open in xarray and rioxarray with the right CRS, transform and values")
	} else {
		// geozarr-go sees what rioxarray sees: its own tests hold it to that.
		gds, err := geozarr.Open(ctx, geozarr.StoreSource(zarr.NewLocalStore(zpath)), "")
		if err != nil {
			t.Fatal(err)
		}
		g, err := gds.Grid(ctx, "chm")
		if err != nil {
			t.Fatal(err)
		}
		tr, err := g.Transform(true)
		if err != nil {
			t.Fatal(err)
		}
		for k := range want {
			if !closeFloat(tr[k], want[k]) {
				t.Errorf("transform %v, want %v", tr, want)
				break
			}
		}
		// As xarray's open_zarr without decode_coords="all", the grid mapping is a plain
		// variable here: its attributes hold the CRS.
		sr := gds.Variable("spatial_ref")
		if sr == nil {
			t.Fatal("no spatial_ref variable")
		}
		text, _ := sr.Attributes["crs_wkt"].(string)
		if _, err := geozarr.ParseWKT(text); err != nil {
			t.Errorf("the CRS %q: %v", text, err)
		}
		d, err := gds.Variable("chm").Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		values, err := d.Float64s()
		if err != nil {
			t.Fatal(err)
		}
		if !sameFloats(values, layers[2].Values) {
			t.Error("the values differ")
		}
		report("rasters", "a DEM, DSM and CHM in Zarr read back through geozarr-go with the right CRS, transform and values")
	}
}
