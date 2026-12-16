package consistency

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/las"
)

// publicFile returns the directory and name of a public file in consistency/out,
// skipping the benchmark if it was not downloaded (see README.md).
func publicFile(b testing.TB, name string) (zarr.Store, string) {
	b.Helper()
	dir := filepath.Join("out", "public")
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		b.Skipf("%s is not in %s", name, dir)
	}
	return zarr.NewLocalStoreReadOnly(dir), name
}

func benchmarkRead(b *testing.B, name string, fields las.Field, concurrency int) {
	store, key := publicFile(b, name)
	ctx := context.Background()
	for b.Loop() {
		r, err := copc.OpenLAZ(ctx, store, key, &copc.Options{Concurrency: concurrency})
		if err != nil {
			b.Fatal(err)
		}
		n := 0
		for p, err := range r.Chunks(ctx, fields) {
			if err != nil {
				b.Fatal(err)
			}
			n += p.Len()
		}
		b.SetBytes(int64(n)) // one "byte" per point: MB/s reads as millions of points per second
	}
}

func BenchmarkAutzenCOPCAllSerial(b *testing.B) {
	benchmarkRead(b, "autzen-classified.copc.laz", las.All, 1)
}
func BenchmarkAutzenCOPCAllParallel(b *testing.B) {
	benchmarkRead(b, "autzen-classified.copc.laz", las.All, 0)
}
func BenchmarkAutzenCOPCXYZSerial(b *testing.B) {
	benchmarkRead(b, "autzen-classified.copc.laz", las.XYZ, 1)
}
func BenchmarkAutzenLAZAllSerial(b *testing.B) {
	benchmarkRead(b, "autzen.laz", las.All, 1)
}
func BenchmarkAutzenLAZAllParallel(b *testing.B) {
	benchmarkRead(b, "autzen.laz", las.All, 0)
}
