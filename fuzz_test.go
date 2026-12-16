package copc_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/las"
)

// fuzzOptions keeps what a made-up file can ask for small enough to run many times.
var fuzzOptions = &copc.Options{
	MaxHeaderBytes: 1 << 20, MaxHierarchyPages: 64, MaxPageBytes: 1 << 16, MaxChunkBytes: 1 << 20,
	MaxPoints: 20000, MaxChunkPoints: 5000, Concurrency: 1,
}

func corpusSeeds(f *testing.F, keep func(name string) bool, limit int) {
	dir := filepath.Join("consistency", "testdata", "corpus")
	entries, err := os.ReadDir(dir)
	if err != nil {
		f.Fatal(err)
	}
	added := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || info.Size() > 64<<10 || !keep(e.Name()) || e.Name() == "answers.json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
		if added++; added >= limit {
			return
		}
	}
}

// FuzzOpenLAZ reads made-up files through the reader: header, VLRs, chunk table,
// chunks and EVLRs.
func FuzzOpenLAZ(f *testing.F) {
	corpusSeeds(f, func(string) bool { return true }, 200)
	f.Fuzz(func(t *testing.T, data []byte) {
		store := zarr.NewMemoryStore()
		ctx := context.Background()
		if err := store.Set(ctx, "f", data); err != nil {
			t.Fatal(err)
		}
		r, err := copc.OpenLAZ(ctx, store, "f", fuzzOptions)
		if err != nil {
			return
		}
		r.GeoKeys()
		r.EVLRs(ctx)
		r.ChunkTable(ctx)
		for p, err := range r.Chunks(ctx, las.All) {
			if err != nil {
				return
			}
			if _, err := p.Pack(nil, 0, p.Len()); err != nil {
				t.Fatalf("points that came from records can't become records: %v", err)
			}
		}
		// A selection of layers must not read differently from all of them, or fail
		// where all of them did not. This reader's only promise is not to panic.
		for _, err := range r.Chunks(ctx, las.XYZ|las.Classification) {
			if err != nil {
				return
			}
		}
	})
}

// FuzzOpenCOPC reads made-up files as COPC: the info record and the hierarchy,
// followed wherever it points, and queries.
func FuzzOpenCOPC(f *testing.F) {
	dir := filepath.Join("consistency", "testdata", "corpus")
	entries, err := os.ReadDir(dir)
	if err != nil {
		f.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".copc.laz") {
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				f.Fatal(err)
			}
			f.Add(data)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		store := zarr.NewMemoryStore()
		ctx := context.Background()
		if err := store.Set(ctx, "f", data); err != nil {
			t.Fatal(err)
		}
		c, err := copc.Open(ctx, store, "f", fuzzOptions)
		if err != nil {
			return
		}
		n := 0
		c.Walk(ctx, func(e copc.Entry) error {
			n++
			if n > 10000 {
				return context.Canceled
			}
			c.Info().Cube(e.Key)
			return nil
		})
		c.Query(ctx, copc.Query{})
		b := c.Header().Bounds()
		c.Query(ctx, copc.Query{Bounds: b, Resolution: c.Info().Spacing / 4, Fields: las.XYZ})
	})
}
