package consistency

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/build"
	"github.com/solomonsealed/copc-go/las"
)

// buildCOPC writes a COPC file from corpus files.
func buildCOPC(t *testing.T, opts build.Options, inputs ...string) []byte {
	t.Helper()
	data, err := tryBuild(opts, inputs...)
	if err != nil {
		t.Fatalf("build of %v: %v", inputs, err)
	}
	return data
}

func tryBuild(opts build.Options, inputs ...string) ([]byte, error) {
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	for _, name := range inputs {
		opts.Inputs = append(opts.Inputs, copc.Input{Store: store, Key: name})
	}
	out := &las.MemoryOutput{}
	err := build.Run(context.Background(), opts, out)
	return out.Data, err
}

// openBytes opens a file held in memory as COPC.
func openBytes(t *testing.T, data []byte) *copc.File {
	t.Helper()
	store := zarr.NewMemoryStore()
	ctx := context.Background()
	if err := store.Set(ctx, "f.copc.laz", data); err != nil {
		t.Fatal(err)
	}
	f, err := copc.Open(ctx, store, "f.copc.laz", nil)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// sortedRecords returns a Points' records, sorted, as a multiset to compare.
func sortedRecords(t *testing.T, p *las.Points) []byte {
	t.Helper()
	data, err := p.Pack(nil, 0, p.Len())
	if err != nil {
		t.Fatal(err)
	}
	size := las.MinRecordLength(p.Format) + p.ExtraSize
	rows := make([][]byte, p.Len())
	for i := range rows {
		rows[i] = data[i*size : (i+1)*size]
	}
	slices.SortFunc(rows, bytes.Compare)
	return bytes.Join(rows, nil)
}

// levelsOf returns the points per level of a file.
func levelsOf(t *testing.T, f *copc.File) map[int32]uint64 {
	t.Helper()
	levels := map[int32]uint64{}
	if err := f.Walk(context.Background(), func(e copc.Entry) error {
		if e.PointCount > 0 {
			levels[e.Key.Level] += uint64(e.PointCount)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return levels
}

// checkDensity compares the cumulative points per level with PDAL's on the same input:
// a query at a resolution gets the cumulative count. It allows a range for the levels
// PDAL fills with more than a few points.
func checkDensity(t *testing.T, name string, got, pdal map[int32]uint64, low, high float64) string {
	t.Helper()
	var line []string
	var a, b uint64
	var levels []int32
	for l := range pdal {
		levels = append(levels, l)
	}
	sort.Slice(levels, func(i, j int) bool { return levels[i] < levels[j] })
	for _, l := range levels {
		a += got[l]
		b += pdal[l]
		ratio := float64(a) / float64(b)
		line = append(line, fmt.Sprintf("L%d %.2f", l, ratio))
		if b > 1000 && (ratio < low || ratio > high) {
			t.Errorf("%s: at level %d, %d points so far, PDAL %d: outside %v to %v", name, l, a, b, low, high)
		}
	}
	return strings.Join(line, ", ")
}

// checkDensityFollowsSpacing is the failure of copc-rs's writer: a query at a level's
// spacing must get at least about one point per occupied cell of that spacing, and not
// many more than a few, or resolution queries return the wrong thing.
func checkDensityFollowsSpacing(t *testing.T, name string, f *copc.File, all *las.Points) {
	t.Helper()
	ctx := context.Background()
	info := f.Info()
	levels := levelsOf(t, f)
	for level := range levels {
		spacing := info.Spacing / float64(int64(1)<<level)
		p, err := f.Query(ctx, copc.Query{Resolution: spacing, Fields: las.XYZ})
		if err != nil {
			t.Fatal(err)
		}
		occupied := map[[3]int64]int{}
		cell := func(x, y, z float64) [3]int64 {
			return [3]int64{int64((x - info.CenterX + info.HalfSize) / spacing), int64((y - info.CenterY + info.HalfSize) / spacing), int64((z - info.CenterZ + info.HalfSize) / spacing)}
		}
		for i := range p.Len() {
			occupied[cell(p.RealX(i), p.RealY(i), p.RealZ(i))]++
		}
		allCells := map[[3]int64]bool{}
		for i := range all.Len() {
			allCells[cell(all.RealX(i), all.RealY(i), all.RealZ(i))] = true
		}
		// Every cell any point occupies has a point in the query, but for the odd point
		// on a cell's edge, whose cell this rounds differently from the build.
		if missing := len(allCells) - len(occupied); missing < 0 || float64(missing) > 0.001*float64(len(allCells)) {
			t.Errorf("%s: at resolution %v (level %d), points in %d cells of the %d that have points", name, spacing, level, len(occupied), len(allCells))
		}
	}
}

// TestBuildCOPC builds COPC files from the corpus, and checks what comes out against the
// points that went in and against PDAL's files from the same inputs.
func TestBuildCOPC(t *testing.T) {
	ctx := context.Background()
	raw, err := os.ReadFile(filepath.Join(*corpusDir, "copc_answers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var answers map[string]copcAnswer
	if err := json.Unmarshal(raw, &answers); err != nil {
		t.Fatal(err)
	}
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	var lines []string
	points := 0
	for _, name := range []string{"terrain_pf6", "terrain_pf7", "terrain_pf8", "terrain_pf6_extra"} {
		data := buildCOPC(t, build.Options{}, name+".las")
		if again := buildCOPC(t, build.Options{}, name+".las"); !bytes.Equal(data, again) {
			t.Errorf("%s: two builds differ", name)
		}
		f := openBytes(t, data)
		report, err := f.Validate(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Errors)+len(report.Warnings) > 0 {
			t.Errorf("%s: %v %v", name, report.Errors, report.Warnings)
		}
		_, in, err := readCorpusFile(ctx, store, name+".las", las.All)
		if err != nil {
			t.Fatal(err)
		}
		all, err := f.Query(ctx, copc.Query{})
		if err != nil {
			t.Fatal(err)
		}
		// Every point, every field, extra bytes included: the untwine bug in QGIS's
		// issue 56942 shuffled extra bytes between points.
		if !bytes.Equal(sortedRecords(t, all), sortedRecords(t, in)) {
			t.Errorf("%s: the points differ from the input's", name)
		}
		if len(in.ExtraDims) > 0 && !slices.Equal(las.MarshalExtraBytes(f.ExtraDims()), las.MarshalExtraBytes(in.ExtraDims)) {
			t.Errorf("%s: the extra-byte descriptions changed", name)
		}
		if f.CRS() == "" {
			t.Errorf("%s: no CRS", name)
		}
		checkDensityFollowsSpacing(t, name, f, in)
		pdal := map[int32]uint64{}
		for l, n := range answers[name+".copc.laz"].Levels {
			level, _ := strconv.Atoi(l)
			pdal[int32(level)] = n
		}
		lines = append(lines, name+": "+checkDensity(t, name, levelsOf(t, f), pdal, 0.75, 1.3))
		points += in.Len()
	}
	report("build", fmt.Sprintf("%d COPC files of %d points: all points and fields equal the input's, cumulative points per level over PDAL's: %s", len(lines), points, strings.Join(lines, "; ")))
}

// TestBuildMemoryBounds builds with little memory, so that buckets go through the
// temporary store and through splitting, and with tiny hierarchy pages.
func TestBuildBoundedMemory(t *testing.T) {
	ctx := context.Background()
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	_, in, err := readCorpusFile(ctx, store, "terrain_pf7.las", las.All)
	if err != nil {
		t.Fatal(err)
	}
	want := sortedRecords(t, in)
	for _, o := range []struct {
		name string
		opts build.Options
	}{
		{"little memory", build.Options{MaxMemory: 1 << 20, Concurrency: 2}},
		{"one point at a time", build.Options{MaxMemory: 64 << 10, Concurrency: 1, LeafPoints: 100}},
		{"tiny pages", build.Options{PageEntries: 9, LeafPoints: 200}},
		{"local temporary store", build.Options{Temp: zarr.NewLocalStore(t.TempDir()), MaxMemory: 1 << 20}},
	} {
		temp := o.opts.Temp
		if temp == nil {
			temp = zarr.NewMemoryStore()
			o.opts.Temp = temp
		}
		data := buildCOPC(t, o.opts, "terrain_pf7.las")
		f := openBytes(t, data)
		report, err := f.Validate(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Errors)+len(report.Warnings) > 0 {
			t.Errorf("%s: %v %v", o.name, report.Errors, report.Warnings)
		}
		all, err := f.Query(ctx, copc.Query{})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(sortedRecords(t, all), want) {
			t.Errorf("%s: the points differ from the input's", o.name)
		}
		if lister, ok := temp.(zarr.ListableStore); ok {
			if keys, err := lister.List(ctx, ""); err != nil || len(keys) != 0 {
				t.Errorf("%s: temporary keys left behind: %v, %v", o.name, keys, err)
			}
		}
	}
}

// TestBuildPages checks that a hierarchy in pages reads like one in a single page, and
// that queries load only the pages they reach.
func TestBuildPages(t *testing.T) {
	ctx := context.Background()
	one := openBytes(t, buildCOPC(t, build.Options{LeafPoints: 200}, "terrain_pf7.las"))
	many := buildCOPC(t, build.Options{LeafPoints: 200, PageEntries: 9}, "terrain_pf7.las")
	counted := &countingStore{Store: zarr.NewMemoryStore()}
	if err := counted.Store.(zarr.WritableStore).Set(ctx, "f", many); err != nil {
		t.Fatal(err)
	}
	f, err := copc.Open(ctx, counted, "f", nil)
	if err != nil {
		t.Fatal(err)
	}
	nodes := func(f *copc.File) []copc.Entry {
		var out []copc.Entry
		if err := f.Walk(ctx, func(e copc.Entry) error {
			if e.PointCount > 0 {
				out = append(out, e)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(out, func(a, b copc.Entry) int { return strings.Compare(a.Key.String(), b.Key.String()) })
		return out
	}
	// A query that stops at the root must not load any page but the root's.
	before := counted.requests.Load()
	if _, err := f.Query(ctx, copc.Query{Resolution: f.Info().Spacing * 2, Fields: las.XYZ}); err != nil {
		t.Fatal(err)
	}
	if n := counted.requests.Load() - before; n > 2 {
		t.Errorf("a query of the root took %d requests", n)
	}
	a, b := nodes(one), nodes(f)
	if len(a) != len(b) || len(a) < 10 {
		t.Fatalf("%d nodes in one page, %d in many", len(a), len(b))
	}
	for i := range a {
		if a[i].Key != b[i].Key || a[i].PointCount != b[i].PointCount {
			t.Errorf("node %d: %+v and %+v", i, a[i], b[i])
		}
	}
	rng := rand.New(rand.NewPCG(1, 1))
	for range 20 {
		q := queryOf(randomQuery(rng, f, 0.3))
		p1, err := one.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		p2, err := f.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if rowsDigest(p1) != rowsDigest(p2) {
			t.Errorf("query %+v differs between one page and many", q)
		}
	}
}

// TestBuildInputs covers several inputs, older formats, and what must be refused.
func TestBuildInputs(t *testing.T) {
	ctx := context.Background()
	store := zarr.NewLocalStoreReadOnly(*corpusDir)

	// Formats 0 to 5 become 6 to 8, keeping what they have.
	for _, name := range []string{"pf0_chunked.las", "pf1_chunked.laszip.laz", "pf3_chunked.las", "pf3_chunked.c100.laszip344.laz", "pf5_chunked.c100.laszip344.laz"} {
		if _, ok := loadAnswers(t, *corpusDir)[name]; !ok {
			continue
		}
		data := buildCOPC(t, build.Options{WKT: WKT1}, name)
		f := openBytes(t, data)
		if report, err := f.Validate(ctx, true); err != nil || len(report.Errors) > 0 {
			t.Errorf("%s: %v, %+v", name, err, report)
		}
		_, in, err := readCorpusFile(ctx, store, name, las.All)
		if err != nil {
			t.Fatal(err)
		}
		all, err := f.Query(ctx, copc.Query{})
		if err != nil {
			t.Fatal(err)
		}
		if all.Len() != in.Len() {
			t.Fatalf("%s: %d points of %d", name, all.Len(), in.Len())
		}
		want := las.Available(in.Format, in.ExtraSize) &^ (las.ScanAngle | las.WavePacket | las.ScannerChannel)
		if d1, d2 := fieldsMultiset(all, want), fieldsMultiset(in, want); d1 != d2 {
			t.Errorf("%s: the fields it had changed", name)
		}
	}

	// Two inputs, with the same coordinates and the same WKT, add up.
	a, b := "terrain_pf7.las", "terrain_pf7.las"
	data := buildCOPC(t, build.Options{}, a, b)
	f := openBytes(t, data)
	if f.Header().PointCount != 80000 {
		t.Errorf("two inputs: %d points", f.Header().PointCount)
	}

	// Inputs that disagree are refused, unless told otherwise.
	if _, err := tryBuild(build.Options{}, "terrain_pf7.las", "terrain_pf6_extra.las"); err == nil {
		t.Error("inputs with different extra bytes were accepted")
	}
	mixed := buildCOPC(t, build.Options{DropExtraBytes: true}, "terrain_pf7.las", "terrain_pf6_extra.las")
	if h := openBytes(t, mixed).Header(); h.ExtraBytes() != 0 || h.PointCount != 48000 || h.Format != 7 {
		t.Errorf("mixed inputs: %d extra bytes, %d points, format %d", h.ExtraBytes(), h.PointCount, h.Format)
	}
	if _, err := tryBuild(build.Options{}, "pf3_chunked.las"); err == nil {
		t.Error("an input without WKT was accepted")
	}
	if _, err := tryBuild(build.Options{Format: 5, WKT: WKT1}, "pf3_chunked.las"); err == nil {
		t.Error("format 5 was accepted")
	}
	if _, err := tryBuild(build.Options{WKT: WKT1}, "pf0_empty.las"); err == nil {
		t.Error("an input without points was accepted")
	}
	if _, err := tryBuild(build.Options{}); err == nil {
		t.Error("no inputs were accepted")
	}
	// A header that lies about its bounds.
	lying, err := os.ReadFile(filepath.Join(*corpusDir, "terrain_pf7.las"))
	if err != nil {
		t.Fatal(err)
	}
	lie := bytes.Clone(lying)
	r, err := copc.OpenLAZ(ctx, store, "terrain_pf7.las", nil)
	if err != nil {
		t.Fatal(err)
	}
	h := *r.Header()
	h.Min[0] += 100
	copy(lie, h.Marshal())
	mem := zarr.NewMemoryStore()
	if err := mem.Set(ctx, "lie.las", lie); err != nil {
		t.Fatal(err)
	}
	out := &las.MemoryOutput{}
	err = build.Run(ctx, build.Options{Inputs: []copc.Input{{Store: mem, Key: "lie.las"}}}, out)
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Errorf("a header that lies about its bounds: %v", err)
	}
	out = &las.MemoryOutput{}
	if err := build.Run(ctx, build.Options{Inputs: []copc.Input{{Store: mem, Key: "lie.las"}}, ScanBounds: true}, out); err != nil {
		t.Errorf("with ScanBounds: %v", err)
	} else if rep, err := openBytes(t, out.Data).Validate(ctx, true); err != nil || len(rep.Errors) > 0 {
		t.Errorf("with ScanBounds: %v, %+v", err, rep)
	}
}

// WKT1 is a WKT string, for inputs that have none.
const WKT1 = `PROJCS["NAD83 / UTM zone 10N",GEOGCS["NAD83",DATUM["North_American_Datum_1983",SPHEROID["GRS 1980",6378137,298.257222101]],PRIMEM["Greenwich",0],UNIT["degree",0.0174532925199433]],PROJECTION["Transverse_Mercator"],PARAMETER["latitude_of_origin",0],PARAMETER["central_meridian",-123],PARAMETER["scale_factor",0.9996],PARAMETER["false_easting",500000],PARAMETER["false_northing",0],UNIT["metre",1],AUTHORITY["EPSG","26910"]]`

// fieldsMultiset returns a digest of some of a Points' columns, row by row, sorted.
func fieldsMultiset(p *las.Points, f las.Field) string {
	sorted := make([]string, p.Len())
	for i := range sorted {
		var b strings.Builder
		if f&las.XYZ != 0 {
			fmt.Fprint(&b, p.X[i], p.Y[i], p.Z[i], " ")
		}
		if f&las.Intensity != 0 {
			fmt.Fprint(&b, p.Intensity[i], " ")
		}
		if f&las.Returns != 0 {
			fmt.Fprint(&b, p.ReturnNumber[i], p.NumberOfReturns[i], " ")
		}
		if f&las.Flags != 0 {
			fmt.Fprint(&b, p.Flags[i], " ")
		}
		if f&las.Classification != 0 {
			fmt.Fprint(&b, p.Classification[i], " ")
		}
		if f&las.UserData != 0 {
			fmt.Fprint(&b, p.UserData[i], " ")
		}
		if f&las.PointSourceID != 0 {
			fmt.Fprint(&b, p.PointSourceID[i], " ")
		}
		if f&las.GPSTime != 0 {
			fmt.Fprint(&b, p.GPSTime[i], " ")
		}
		if f&las.RGB != 0 {
			fmt.Fprint(&b, p.Red[i], p.Green[i], p.Blue[i], " ")
		}
		if f&las.NIR != 0 {
			fmt.Fprint(&b, p.NIR[i], " ")
		}
		sorted[i] = b.String()
	}
	sort.Strings(sorted)
	return digest([]byte(strings.Join(sorted, "\n")))
}

// copccVerdict runs copc-validator on a file and returns what it failed and warned of.
func copccVerdict(t *testing.T, path string) (fails, warns []string) {
	t.Helper()
	bin := filepath.Join("node_modules", ".bin", "copcc")
	if _, err := os.Stat(bin); err != nil {
		t.Skip("install copc-validator to run: (cd consistency && npm ci)")
	}
	report := path + ".report.json"
	cmd := exec.Command(bin, "--deep", "-m", "--output="+report, path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("copcc %s: %v\n%s", path, err, out)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Checks []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Info   any    `json:"info"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.Checks {
		switch c.Status {
		case "fail":
			fails = append(fails, fmt.Sprintf("%s: %v", c.ID, c.Info))
		case "warn":
			warns = append(warns, fmt.Sprintf("%s: %v", c.ID, c.Info))
		}
	}
	return fails, warns
}

// checkCopcverify runs copcverify on a file if COPCVERIFY names a build of it: see
// README.md. It always exits with 0, and lists what it finds under a heading.
func checkCopcverify(t *testing.T, name, path string) bool {
	t.Helper()
	bin := os.Getenv("COPCVERIFY")
	if bin == "" {
		return false
	}
	var stderr bytes.Buffer
	cmd := exec.Command(bin, path)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Errorf("%s: copcverify: %v\n%s", name, err, stderr.String())
	} else if strings.Contains(stderr.String(), "ERRORS") {
		t.Errorf("%s: copcverify:\n%s", name, stderr.String())
	}
	return true
}

// validatedCases are the builds whose copc-validator verdict is recorded. A build is
// deterministic, so a recording says the bytes a replay rebuilds passed.
var validatedCases = []struct {
	name  string
	opts  build.Options
	input string
}{
	{"pf6", build.Options{}, "terrain_pf6.las"},
	{"pf7", build.Options{}, "terrain_pf7.las"},
	{"pf8", build.Options{}, "terrain_pf8.las"},
	{"pf6 with extra bytes", build.Options{}, "terrain_pf6_extra.las"},
	{"pf7 with small nodes", build.Options{LeafPoints: 200}, "terrain_pf7.las"},
	{"pf7 with tiny hierarchy pages", build.Options{LeafPoints: 200, PageEntries: 9}, "terrain_pf7.las"},
	{"pf7 from little memory", build.Options{MaxMemory: 1 << 20, Concurrency: 2}, "terrain_pf7.las"},
}

const validatedFile = "testdata/validated.json"

// validated is the recording of copc-validator's verdicts.
type validated map[string]struct {
	SHA   string   `json:"sha"`
	Fails []string `json:"fails"`
	Warns []string `json:"warns"`
}

// TestValidatorVerdicts checks that each build still gives the bytes copc-validator
// passed. Live, it asks copc-validator again, along with PDAL and laspy; with
// -copc.record, it stores the answers.
func TestValidatorVerdicts(t *testing.T) {
	ctx := context.Background()
	recorded := validated{}
	if raw, err := os.ReadFile(validatedFile); err == nil {
		if err := json.Unmarshal(raw, &recorded); err != nil {
			t.Fatal(err)
		}
	} else if !*recordFlag {
		t.Fatal(err)
	}
	live := pythonPath() != ""
	dir := t.TempDir()
	reads, verified := 0, 0
	for _, c := range validatedCases {
		data := buildCOPC(t, c.opts, c.input)
		sha := digest(data)
		if live {
			path := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "_")+".copc.laz")
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
			fails, warns := copccVerdict(t, path)
			if len(fails) > 0 {
				t.Errorf("%s: copc-validator fails it: %v", c.name, fails)
			}
			if checkCopcverify(t, c.name, path) {
				verified++
			}
			o := pythonOracle(t)
			f := openBytes(t, data)
			all, err := f.Query(ctx, copc.Query{})
			if err != nil {
				t.Fatal(err)
			}
			records, err := all.Pack(nil, 0, all.Len())
			if err != nil {
				t.Fatal(err)
			}
			_ = records
			for _, backend := range []string{"laszip", "lazrs"} {
				var got struct {
					Points  int    `json:"points"`
					Records string `json:"records"`
				}
				if err := o.call("read_laspy", map[string]any{"path": path, "backend": backend}, &got); err != nil {
					t.Errorf("%s: %s refuses it: %v", c.name, backend, err)
					continue
				}
				if got.Points != all.Len() {
					t.Errorf("%s: %s reads %d points of %d", c.name, backend, got.Points, all.Len())
				}
				// laspy reads the file front to back as LAZ, which is file order;
				// Go's whole-file read is the same.
				_, seq, err := func() (*copc.Reader, *las.Points, error) {
					r := f.Reader()
					p, err := r.ReadAll(ctx, las.All)
					return r, p, err
				}()
				if err != nil {
					t.Fatal(err)
				}
				rec, err := seq.Pack(nil, 0, seq.Len())
				if err != nil {
					t.Fatal(err)
				}
				if digest(rec) != got.Records {
					t.Errorf("%s: %s reads other points", c.name, backend)
				}
				reads++
			}
			var readers struct {
				Count  int    `json:"count"`
				Digest string `json:"digest"`
			}
			if err := o.call("read_pdal", map[string]any{"path": path}, &readers); err != nil {
				t.Errorf("%s: readers.las refuses it: %v", c.name, err)
			} else if readers.Count != all.Len() || readers.Digest != rowsDigest(all) {
				t.Errorf("%s: readers.las reads other points", c.name)
			}
			reads++
			// PDAL's readers.copc against Go, for random queries, on Go's file.
			rng := rand.New(rand.NewPCG(uint64(len(c.name)), 11))
			compareWithPDAL(t, o, f, path, rng, 10, 0.3)
			if *recordFlag {
				recorded[c.name] = struct {
					SHA   string   `json:"sha"`
					Fails []string `json:"fails"`
					Warns []string `json:"warns"`
				}{sha, fails, warns}
			}
		}
		if !*recordFlag {
			r, ok := recorded[c.name]
			if !ok {
				t.Errorf("%s: no recorded verdict: re-record", c.name)
			} else if r.SHA != sha {
				t.Errorf("%s: the build's bytes changed since copc-validator passed them: re-record", c.name)
			} else if len(r.Fails) > 0 {
				t.Errorf("%s: recorded failures: %v", c.name, r.Fails)
			}
		}
	}
	if *recordFlag {
		data, err := json.MarshalIndent(recorded, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(validatedFile, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	line := fmt.Sprintf("%d builds match the bytes copc-validator --deep passed", len(validatedCases))
	if live {
		validators := "copc-validator --deep"
		if verified == len(validatedCases) {
			validators += " and copcverify"
		}
		line = fmt.Sprintf("%d builds passed %s live, read %d times by laspy and PDAL, and 10 random queries each by readers.copc", len(validatedCases), validators, reads)
	}
	report("validator", line)
}
