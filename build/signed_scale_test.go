package build_test

import (
	"context"
	"fmt"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/build"
	"github.com/solomonsealed/copc-go/las"
	"github.com/solomonsealed/copc-go/laz"
)

func TestBuildWithSignedScales(t *testing.T) {
	for _, tc := range []struct {
		name  string
		scale [3]float64
	}{
		{"positive", [3]float64{0.125, 0.25, 0.5}},
		{"negative x", [3]float64{-0.125, 0.25, 0.5}},
		{"negative y and z", [3]float64{0.125, -0.25, -0.5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const n = 7
			offset := [3]float64{50, 100, 200}
			h := &las.Header{VersionMajor: 1, VersionMinor: 4, Format: 6,
				RecordLength: 30, Scale: tc.scale, Offset: offset, GlobalEncoding: las.EncodingWKT}
			p := las.NewPoints(6, 0, las.All, n)
			p.Scale, p.Offset = tc.scale, offset
			want := make(map[[3]int32]int, n)
			lo, hi := offset, offset
			for i := range n {
				p.X[i], p.Y[i], p.Z[i] = 80*int32(i), 20*int32(i), 12*int32(i)
				p.ReturnNumber[i], p.NumberOfReturns[i] = 1, 1
				want[[3]int32{p.X[i], p.Y[i], p.Z[i]}]++
				for axis, value := range [3]int32{p.X[i], p.Y[i], p.Z[i]} {
					real := las.Real(value, tc.scale[axis], offset[axis])
					lo[axis], hi[axis] = min(lo[axis], real), max(hi[axis], real)
				}
			}
			lasOut := &las.MemoryOutput{}
			writer, err := las.NewWriter(lasOut, h, []las.VLR{{UserID: las.ProjectionUserID, RecordID: las.WKTRecordID, Data: []byte("LOCAL_CS[\"test\"]\x00")}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := writer.WritePoints(p); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			lasHeader, _, err := las.ParseHeader(lasOut.Data)
			if err != nil {
				t.Fatal(err)
			}
			if lasHeader.Min != lo || lasHeader.Max != hi {
				t.Errorf("LAS header bounds = %v to %v, want %v to %v", lasHeader.Min, lasHeader.Max, lo, hi)
			}
			lazOut := &las.MemoryOutput{}
			lazHeaderIn := &las.Header{VersionMajor: 1, VersionMinor: 4, Format: 6,
				RecordLength: 30, Scale: tc.scale, Offset: offset}
			lazWriter, err := laz.NewWriter(lazOut, lazHeaderIn, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := lazWriter.WritePoints(p); err != nil {
				t.Fatal(err)
			}
			if err := lazWriter.Close(); err != nil {
				t.Fatal(err)
			}
			lazHeader, _, err := las.ParseHeader(lazOut.Data)
			if err != nil {
				t.Fatal(err)
			}
			if lazHeader.Min != lo || lazHeader.Max != hi {
				t.Errorf("LAZ header bounds = %v to %v, want %v to %v", lazHeader.Min, lazHeader.Max, lo, hi)
			}
			store := zarr.NewMemoryStore()
			if err := store.Set(ctx, "in.las", lasOut.Data); err != nil {
				t.Fatal(err)
			}
			for _, scan := range []bool{false, true} {
				t.Run(fmt.Sprintf("scan=%t", scan), func(t *testing.T) {
					out := &las.MemoryOutput{}
					if err := build.Run(ctx, build.Options{
						Inputs:     []copc.Input{{Store: store, Key: "in.las"}},
						ScanBounds: scan, Concurrency: 1, MaxMemory: 8 << 20,
					}, out); err != nil {
						t.Fatal(err)
					}
					if err := store.Set(ctx, "out.copc.laz", out.Data); err != nil {
						t.Fatal(err)
					}
					r, err := copc.Open(ctx, store, "out.copc.laz", nil)
					if err != nil {
						t.Fatal(err)
					}
					hdr := r.Header()
					if hdr.Min != lo || hdr.Max != hi || hdr.Scale != tc.scale || hdr.Offset != offset || hdr.PointCount != n {
						t.Fatalf("COPC header bounds %v to %v, scale %v, offset %v, point count %d", hdr.Min, hdr.Max, hdr.Scale, hdr.Offset, hdr.PointCount)
					}
					got, err := r.Query(ctx, copc.Query{Fields: las.All})
					if err != nil {
						t.Fatal(err)
					}
					missing := make(map[[3]int32]int, n)
					for key, count := range want {
						missing[key] = count
					}
					for i := 0; i < got.Len(); i++ {
						key := [3]int32{got.X[i], got.Y[i], got.Z[i]}
						if missing[key] == 0 {
							t.Errorf("unexpected or duplicate point %v", key)
						}
						delete(missing, key)
					}
					if len(missing) != 0 {
						t.Errorf("missing points %v", missing)
					}
				})
			}
		})
	}
}
