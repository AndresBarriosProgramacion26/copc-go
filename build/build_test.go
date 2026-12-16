package build_test

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/build"
	"github.com/solomonsealed/copc-go/las"
)

// lasFile returns a LAS file of random points on a surface.
func lasFile(t testing.TB, n int, format uint8, seed uint64, wkt string) []byte {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 1))
	p := las.NewPoints(format, 0, las.All, n)
	p.Scale, p.Offset = [3]float64{0.01, 0.01, 0.01}, [3]float64{100, 200, 0}
	for i := range n {
		p.X[i] = int32(rng.IntN(100000))
		p.Y[i] = int32(rng.IntN(100000))
		p.Z[i] = int32(rng.IntN(500))
		p.GPSTime[i] = float64(i)
		p.Intensity[i] = uint16(rng.IntN(65536))
		p.ReturnNumber[i], p.NumberOfReturns[i] = 1, 1
		p.Classification[i] = uint8(rng.IntN(32))
	}
	h := &las.Header{VersionMajor: 1, VersionMinor: 4, Format: format, RecordLength: uint16(las.MinRecordLength(format)), Scale: p.Scale, Offset: p.Offset, GlobalEncoding: las.EncodingWKT}
	out := &las.MemoryOutput{}
	w, err := las.NewWriter(out, h, []las.VLR{{UserID: las.ProjectionUserID, RecordID: las.WKTRecordID, Data: append([]byte(wkt), 0)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WritePoints(p); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Data
}

func TestRunSmall(t *testing.T) {
	ctx := context.Background()
	store := zarr.NewMemoryStore()
	if err := store.Set(ctx, "a.las", lasFile(t, 5000, 7, 1, "WKT")); err != nil {
		t.Fatal(err)
	}
	temp := zarr.NewMemoryStore()
	out := &las.MemoryOutput{}
	err := build.Run(ctx, build.Options{Inputs: []copc.Input{{Store: store, Key: "a.las"}}, Temp: temp, LeafPoints: 500}, out)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "a.copc.laz", out.Data); err != nil {
		t.Fatal(err)
	}
	f, err := copc.Open(ctx, store, "a.copc.laz", nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.CRS() != "WKT" || f.Header().PointCount != 5000 {
		t.Errorf("crs %q, %d points", f.CRS(), f.Header().PointCount)
	}
	p, err := f.Query(ctx, copc.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Len() != 5000 {
		t.Errorf("read %d points", p.Len())
	}
	if keys, _ := temp.List(ctx, ""); len(keys) != 0 {
		t.Errorf("temporary keys left: %v", keys)
	}
}

// Builds sharing a temporary store don't step on each other's keys.
func TestSharedTemp(t *testing.T) {
	ctx := context.Background()
	store := zarr.NewMemoryStore()
	if err := store.Set(ctx, "a.las", lasFile(t, 20000, 7, 2, "WKT")); err != nil {
		t.Fatal(err)
	}
	temp := zarr.NewMemoryStore()
	opts := build.Options{Inputs: []copc.Input{{Store: store, Key: "a.las"}}, Temp: temp, MaxMemory: 1 << 18, Concurrency: 1, LeafPoints: 500}
	var alone las.MemoryOutput
	if err := build.Run(ctx, opts, &alone); err != nil {
		t.Fatal(err)
	}
	outs := make([]las.MemoryOutput, 4)
	errs := make(chan error, len(outs))
	for i := range outs {
		go func() { errs <- build.Run(ctx, opts, &outs[i]) }()
	}
	for range outs {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	for i := range outs {
		if string(outs[i].Data) != string(alone.Data) {
			t.Errorf("build %d differs from one that ran alone", i)
		}
	}
	if keys, _ := temp.List(ctx, ""); len(keys) != 0 {
		t.Errorf("temporary keys left: %v", keys)
	}
}

// failingTemp fails after a number of writes, for the cleanup after a failure.
type failingTemp struct {
	*zarr.MemoryStore
	left int
	mu   sync.Mutex
}

func (f *failingTemp) Set(ctx context.Context, key string, value []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.left--; f.left < 0 {
		return errors.New("the disk is full")
	}
	return f.MemoryStore.Set(ctx, key, value)
}

func TestFailureCleansUp(t *testing.T) {
	ctx := context.Background()
	store := zarr.NewMemoryStore()
	if err := store.Set(ctx, "a.las", lasFile(t, 20000, 7, 3, "WKT")); err != nil {
		t.Fatal(err)
	}
	temp := &failingTemp{MemoryStore: zarr.NewMemoryStore(), left: 3}
	var out las.MemoryOutput
	err := build.Run(ctx, build.Options{Inputs: []copc.Input{{Store: store, Key: "a.las"}}, Temp: temp, MaxMemory: 1 << 18, Concurrency: 2}, &out)
	if err == nil || !strings.Contains(err.Error(), "disk is full") {
		t.Fatalf("the build said %v", err)
	}
	if keys, _ := temp.List(ctx, ""); len(keys) != 0 {
		t.Errorf("temporary keys left after a failure: %v", keys)
	}
}

// A pile of identical points can't be divided: past MaxMemory, that is an error, not a
// load of all of them into memory.
func TestIdenticalPoints(t *testing.T) {
	ctx := context.Background()
	p := las.NewPoints(6, 0, las.All, 5000)
	p.Scale = [3]float64{0.01, 0.01, 0.01}
	h := &las.Header{VersionMajor: 1, VersionMinor: 4, Format: 6, RecordLength: 30, Scale: p.Scale, GlobalEncoding: las.EncodingWKT}
	var in las.MemoryOutput
	w, err := las.NewWriter(&in, h, []las.VLR{{UserID: las.ProjectionUserID, RecordID: las.WKTRecordID, Data: []byte("WKT\x00")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WritePoints(p); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	store := zarr.NewMemoryStore()
	if err := store.Set(ctx, "same.las", in.Data); err != nil {
		t.Fatal(err)
	}
	opts := build.Options{Inputs: []copc.Input{{Store: store, Key: "same.las"}}, Concurrency: 1}
	opts.MaxMemory = 1 << 16
	var small las.MemoryOutput
	if err := build.Run(ctx, opts, &small); err == nil {
		t.Error("5000 identical points in 64 KiB were accepted")
	}
	opts.MaxMemory = 1 << 20
	var fine las.MemoryOutput
	if err := build.Run(ctx, opts, &fine); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "same.copc.laz", fine.Data); err != nil {
		t.Fatal(err)
	}
	f, err := copc.Open(ctx, store, "same.copc.laz", nil)
	if err != nil {
		t.Fatal(err)
	}
	all, err := f.Query(ctx, copc.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if all.Len() != 5000 {
		t.Errorf("%d points", all.Len())
	}
	if rep, err := f.Validate(ctx, true); err != nil || len(rep.Errors) > 0 {
		t.Errorf("%v, %+v", err, rep)
	}
}
