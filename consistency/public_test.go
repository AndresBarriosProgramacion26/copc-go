package consistency

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	zarr "github.com/solomonsealed/zarr-go"
	"github.com/solomonsealed/zarr-go/httpstore"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/build"
	"github.com/solomonsealed/copc-go/las"
)

// liveOnly skips a test that uses the network, unless COPC_PUBLIC_LIVE is set.
func liveOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("COPC_PUBLIC_LIVE") == "" {
		t.Skip("set COPC_PUBLIC_LIVE=1 to compare public files over the network")
	}
}

// countingStore counts what a store is asked for.
type countingStore struct {
	zarr.Store
	requests, bytes atomic.Int64
}

func (c *countingStore) Get(ctx context.Context, key string, r zarr.ByteRange) ([]byte, bool, error) {
	data, ok, err := c.Store.Get(ctx, key, r)
	c.requests.Add(1)
	c.bytes.Add(int64(len(data)))
	return data, ok, err
}

// randomQuery returns a box of a few percent of a file's area, with a resolution
// from the root's spacing downwards.
func randomQuery(rng *rand.Rand, f *copc.File, share float64) queryAnswer {
	b := f.Header().Bounds()
	info := f.Info()
	w, h := (b.MaxX-b.MinX)*share, (b.MaxY-b.MinY)*share
	x, y := b.MinX+rng.Float64()*(b.MaxX-b.MinX-w), b.MinY+rng.Float64()*(b.MaxY-b.MinY-h)
	q := queryAnswer{Bounds: []float64{x, y, -1e9, x + w, y + h, 1e9}}
	if rng.IntN(3) > 0 {
		q.Resolution = info.Spacing / float64(int(1)<<rng.IntN(6))
	}
	return q
}

// compareWithPDAL runs random queries through both readers. target is the path or
// URL PDAL reads, the same file f has open.
func compareWithPDAL(t *testing.T, o *oracle, f *copc.File, target string, rng *rand.Rand, count int, share float64) {
	t.Helper()
	ctx := context.Background()
	for i := range count {
		q := randomQuery(rng, f, share)
		var want struct {
			Count  int    `json:"count"`
			Digest string `json:"digest"`
		}
		req := map[string]any{"path": target, "bounds": q.Bounds}
		if q.Resolution > 0 {
			req["resolution"] = q.Resolution
		}
		if err := o.call("copc_query", req, &want); err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
		start := time.Now()
		p, err := f.Query(ctx, queryOf(q))
		if err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
		t.Logf("query %d: %d points, resolution %.3f, in %v", i, p.Len(), q.Resolution, time.Since(start).Round(time.Millisecond))
		if p.Len() != want.Count {
			t.Errorf("query %d (%+v): %d points, PDAL returned %d", i, q, p.Len(), want.Count)
		} else if rowsDigest(p) != want.Digest {
			t.Errorf("query %d (%+v): the points differ from PDAL's", i, q)
		}
	}
}

// TestAutzenQueries compares random queries on Autzen, from a local copy, with
// PDAL, and reads the whole file against both LAZ backends.
func TestAutzenQueries(t *testing.T) {
	liveOnly(t)
	o := pythonOracle(t)
	store, key := publicFile(t, "autzen-classified.copc.laz")
	ctx := context.Background()
	f, err := copc.Open(ctx, store, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	nodes, levels := 0, map[int32]int{}
	if err := f.Walk(ctx, func(e copc.Entry) error {
		if e.PointCount > 0 {
			nodes++
			levels[e.Key.Level] += int(e.PointCount)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d nodes, points per level %v, info %+v", nodes, levels, f.Info())
	rng := rand.New(rand.NewPCG(1, 2))
	abs, _ := filepath.Abs(filepath.Join("out", "public", key))
	compareWithPDAL(t, o, f, abs, rng, 40, 0.1)
	report("autzen", fmt.Sprintf("40 random queries on %d nodes, the same multisets as readers.copc", nodes))

	all, err := f.Query(ctx, copc.Query{})
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Count  int    `json:"count"`
		Digest string `json:"digest"`
	}
	if err := o.call("read_pdal", map[string]any{"path": abs}, &want); err != nil {
		t.Fatal(err)
	}
	if all.Len() != want.Count || rowsDigest(all) != want.Digest {
		t.Errorf("all %d points differ from readers.las's %d", all.Len(), want.Count)
	}
}

// TestRemoteCOPC queries files too large to download, over HTTP, against PDAL
// reading the same URLs, and keeps an eye on how little they fetch.
func TestRemoteCOPC(t *testing.T) {
	liveOnly(t)
	o := pythonOracle(t)
	ctx := context.Background()
	const base = "https://s3.amazonaws.com/hobu-lidar/"
	http, err := httpstore.New(base, nil)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(3, 4))
	for _, c := range []struct {
		key   string
		share float64
	}{{"autzen-classified.copc.laz", 0.1}, {"sofi.copc.laz", 0.01}, {"millsite.copc.laz", 0.01}} {
		store := &countingStore{Store: http}
		f, err := copc.Open(ctx, store, c.key, nil)
		if err != nil {
			t.Errorf("%s: %v", c.key, err)
			continue
		}
		h := f.Header()
		t.Logf("%s: %d points, format %d; opening took %d requests, %d bytes", c.key, h.PointCount, h.Format, store.requests.Load(), store.bytes.Load())
		compareWithPDAL(t, o, f, base+c.key, rng, 6, c.share)
		t.Logf("%s: %d requests, %.1f MB fetched", c.key, store.requests.Load(), float64(store.bytes.Load())/1e6)
		report("remote "+c.key, fmt.Sprintf("6 random queries of %d points over HTTP, %d requests, %.1f MB, the same multisets as readers.copc", h.PointCount, store.requests.Load(), float64(store.bytes.Load())/1e6))
	}
}

// Test3DEPQueries compares random queries on a USGS 3DEP tile with PDAL. The tile
// comes from Planetary Computer's 3dep-lidar-copc collection (see README.md).
func Test3DEPQueries(t *testing.T) {
	liveOnly(t)
	o := pythonOracle(t)
	store, key := publicFile(t, "3dep.copc.laz")
	ctx := context.Background()
	f, err := copc.Open(ctx, store, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	nodes, pages := 0, map[int32]int{}
	if err := f.Walk(ctx, func(e copc.Entry) error {
		if e.PointCount > 0 {
			nodes++
			pages[e.Key.Level] += int(e.PointCount)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := f.Header()
	t.Logf("format %d, %d points, %d nodes, points per level %v, %+v", h.Format, h.PointCount, nodes, pages, f.Info())
	rng := rand.New(rand.NewPCG(5, 6))
	abs, _ := filepath.Abs(filepath.Join("out", "public", key))
	compareWithPDAL(t, o, f, abs, rng, 30, 0.1)
	report("3dep", fmt.Sprintf("30 random queries of %d points in %d nodes, the same multisets as readers.copc", h.PointCount, nodes))
}

// TestPublicBuild builds COPC files from public files with little memory, and compares
// them with the input and with PDAL's files from the same input: PDAL takes minutes, so
// it reuses files in out/study if they are there.
func TestPublicBuild(t *testing.T) {
	liveOnly(t)
	o := pythonOracle(t)
	ctx := context.Background()
	for _, c := range []struct {
		input, pdal string
	}{
		{"autzen.laz", "autzen.pdal.copc.laz"},
		{"3dep.copc.laz", "3dep.pdal.copc.laz"},
	} {
		store, key := publicFile(t, c.input)
		dir := t.TempDir()
		f, err := os.Create(filepath.Join(dir, "out.copc.laz"))
		if err != nil {
			t.Fatal(err)
		}
		opts := build.Options{Inputs: []copc.Input{{Store: store, Key: key}}, Temp: zarr.NewLocalStore(t.TempDir()), MaxMemory: 1 << 30}
		start := time.Now()
		if err := build.Run(ctx, opts, las.FileOutput{File: f}); err != nil {
			t.Fatalf("%s: %v", c.input, err)
		}
		took := time.Since(start)
		f.Close()
		path := f.Name()
		out, err := copc.Open(ctx, zarr.NewLocalStoreReadOnly(dir), "out.copc.laz", nil)
		if err != nil {
			t.Fatal(err)
		}
		rep, err := out.Validate(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Errors)+len(rep.Warnings) > 0 {
			t.Errorf("%s: %v %v", c.input, rep.Errors, rep.Warnings)
		}
		fails, warns := copccVerdict(t, path)
		if len(fails) > 0 {
			t.Errorf("%s: copc-validator fails it: %v", c.input, fails)
		}
		checkCopcverify(t, c.input, path)
		// Every point, against PDAL's reading of the input.
		abs, _ := filepath.Abs(filepath.Join("out", "public", c.input))
		var want struct {
			Count  int    `json:"count"`
			Digest string `json:"digest"`
		}
		if err := o.call("read_pdal", map[string]any{"path": abs}, &want); err != nil {
			t.Fatal(err)
		}
		all, err := out.Query(ctx, copc.Query{})
		if err != nil {
			t.Fatal(err)
		}
		if all.Len() != want.Count || rowsDigest(all) != want.Digest {
			t.Errorf("%s: the %d points differ from the %d of the input", c.input, all.Len(), want.Count)
		}
		compareWithPDAL(t, o, out, path, rand.New(rand.NewPCG(7, 8)), 10, 0.1)
		line := ""
		pdalPath := filepath.Join("out", "study", c.pdal)
		if _, err := os.Stat(pdalPath); err == nil {
			p, err := copc.Open(ctx, zarr.NewLocalStoreReadOnly(filepath.Dir(pdalPath)), c.pdal, nil)
			if err != nil {
				t.Fatal(err)
			}
			line = checkDensity(t, c.input, levelsOf(t, out), levelsOf(t, p), 0.7, 1.3)
		}
		report("public build "+c.input, fmt.Sprintf("%d points in %v with 1 GiB planned, %d nodes; copc-validator --deep: %d fails, %d warnings (%v); the same points as readers.las, and 10 queries as readers.copc; cumulative points per level over PDAL's: %s", all.Len(), took.Round(time.Second), rep.Nodes, len(fails), len(warns), warns, line))
	}
}
