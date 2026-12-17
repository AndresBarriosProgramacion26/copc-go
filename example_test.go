package copc_test

import (
	"context"
	"fmt"
	"math"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/las"
	zarr "github.com/solomonsealed/zarr-go"
)

func ExampleFile_Query() {
	ctx := context.Background()
	store := zarr.NewLocalStore("consistency/testdata/corpus")
	file, err := copc.Open(ctx, store, "terrain_pf6.copc.laz", nil)
	if err != nil {
		fmt.Println("open COPC:", err)
		return
	}

	// Bounds are inclusive, in the file's coordinate system.
	points, err := file.Query(ctx, copc.Query{
		Bounds: las.Bounds{
			MinX: 2050, MaxX: 2100,
			MinY: 4050, MaxY: 4100,
			MinZ: 1585, MaxZ: 1639,
		},
		Fields: las.XYZ | las.Classification,
	})
	if err != nil {
		fmt.Println("query COPC:", err)
		return
	}
	if points.Len() == 0 {
		fmt.Println("no points in bounds")
		return
	}

	minX := math.Inf(1)
	ground := 0
	for i, class := range points.Classification {
		// RealX applies the file scale and offset to the stored integer.
		minX = math.Min(minX, points.RealX(i))
		if class == 2 { // LAS classification 2 is ground.
			ground++
		}
	}
	fmt.Printf("%d points, %d classified as ground\n", points.Len(), ground)
	fmt.Printf("Minimum X in file coordinates: %.2f\n", minX)

	// Output:
	// 1274 points, 890 classified as ground
	// Minimum X in file coordinates: 2050.04
}
