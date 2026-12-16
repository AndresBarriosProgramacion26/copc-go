package consistency

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/las"
)

// queryAnswer is what readers.copc returned for a query.
type queryAnswer struct {
	Bounds     []float64 `json:"bounds"`
	Resolution float64   `json:"resolution"`
	Count      int       `json:"count"`
	Digest     string    `json:"digest"`
}

type copcAnswer struct {
	Levels  map[string]uint64 `json:"levels"`
	Queries []queryAnswer     `json:"queries"`
}

// rowsDigest returns the digest of a Points as the oracle's sorted rows.
func rowsDigest(p *las.Points) string {
	n := p.Len()
	hasGPS := las.HasGPSTime(p.Format)
	hasRGB := las.HasRGB(p.Format)
	hasNIR := las.HasNIR(p.Format)
	size := 12 + 2 + 4 + 2
	if hasGPS {
		size += 8
	}
	if hasRGB {
		size += 6
	}
	if hasNIR {
		size += 2
	}
	data := make([]byte, 0, n*size)
	le := binary.LittleEndian
	for i := range n {
		data = le.AppendUint32(data, uint32(p.X[i]))
		data = le.AppendUint32(data, uint32(p.Y[i]))
		data = le.AppendUint32(data, uint32(p.Z[i]))
		data = le.AppendUint16(data, p.Intensity[i])
		data = append(data, p.ReturnNumber[i], p.NumberOfReturns[i], p.Classification[i], p.UserData[i])
		data = le.AppendUint16(data, p.PointSourceID[i])
		if hasGPS {
			data = le.AppendUint64(data, math.Float64bits(p.GPSTime[i]))
		}
		if hasRGB {
			data = le.AppendUint16(data, p.Red[i])
			data = le.AppendUint16(data, p.Green[i])
			data = le.AppendUint16(data, p.Blue[i])
		}
		if hasNIR {
			data = le.AppendUint16(data, p.NIR[i])
		}
	}
	// Numeric order, field by field, as NumPy sorts a structured array.
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool {
		i, j := idx[a], idx[b]
		for _, c := range []int{0, 4, 8} {
			x, y := int32(le.Uint32(data[i*size+c:])), int32(le.Uint32(data[j*size+c:]))
			if x != y {
				return x < y
			}
		}
		ri, rj := data[i*size+12:(i+1)*size], data[j*size+12:(j+1)*size]
		for k := 0; k < 2; k += 2 { // Intensity
			if x, y := le.Uint16(ri[k:]), le.Uint16(rj[k:]); x != y {
				return x < y
			}
		}
		for k := 2; k < 6; k++ {
			if ri[k] != rj[k] {
				return ri[k] < rj[k]
			}
		}
		if x, y := le.Uint16(ri[6:]), le.Uint16(rj[6:]); x != y {
			return x < y
		}
		k := 8
		if hasGPS {
			if x, y := le.Uint64(ri[8:]), le.Uint64(rj[8:]); x != y {
				return x < y
			}
			k = 16
		}
		for ; k+1 < len(ri); k += 2 {
			if x, y := le.Uint16(ri[k:]), le.Uint16(rj[k:]); x != y {
				return x < y
			}
		}
		return false
	})
	sorted := make([]byte, 0, len(data))
	for _, i := range idx {
		sorted = append(sorted, data[i*size:(i+1)*size]...)
	}
	return digest(sorted)
}

func queryOf(a queryAnswer) copc.Query {
	q := copc.Query{Resolution: a.Resolution, Fields: las.XYZ | las.Intensity | las.Returns | las.Classification | las.UserData | las.PointSourceID | las.GPSTime | las.RGB | las.NIR}
	if len(a.Bounds) == 6 {
		q.Bounds = las.Bounds{MinX: a.Bounds[0], MinY: a.Bounds[1], MinZ: a.Bounds[2], MaxX: a.Bounds[3], MaxY: a.Bounds[4], MaxZ: a.Bounds[5]}
	}
	return q
}

// TestCOPCQueries checks queries against what PDAL's readers.copc returned for the
// same bounds and resolutions: the same multiset of points.
func TestCOPCQueries(t *testing.T) { checkQueries(t, *corpusDir) }

func checkQueries(t *testing.T, dir string) {
	raw, err := os.ReadFile(filepath.Join(dir, "copc_answers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var answers map[string]copcAnswer
	if err := json.Unmarshal(raw, &answers); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store := zarr.NewLocalStoreReadOnly(dir)
	queries, points := 0, 0
	for name, a := range answers {
		f, err := copc.Open(ctx, store, name, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		levels := map[string]uint64{}
		err = f.Walk(ctx, func(e copc.Entry) error {
			if e.PointCount > 0 {
				levels[fmt.Sprint(e.Key.Level)] += uint64(e.PointCount)
			}
			return nil
		})
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if fmt.Sprint(levels) != fmt.Sprint(a.Levels) {
			t.Errorf("%s: points per level %v, want %v", name, levels, a.Levels)
		}
		for i, qa := range a.Queries {
			p, err := f.Query(ctx, queryOf(qa))
			if err != nil {
				t.Errorf("%s: query %d: %v", name, i, err)
				continue
			}
			if p.Len() != qa.Count {
				t.Errorf("%s: query %d (%+v): %d points, PDAL returned %d", name, i, qa, p.Len(), qa.Count)
				continue
			}
			if d := rowsDigest(p); d != qa.Digest {
				t.Errorf("%s: query %d (%+v): the points differ from PDAL's", name, i, qa)
			}
			queries++
			points += p.Len()
		}
	}
	report("copc queries", fmt.Sprintf("%d queries, %d points, the same multisets as readers.copc", queries, points))
}

// TestCOPCFieldsAlone checks that a query for few fields returns those fields as a
// full query does, and allocates nothing else.
func TestCOPCFieldsAlone(t *testing.T) {
	ctx := context.Background()
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	f, err := copc.Open(ctx, store, "terrain_pf7.copc.laz", nil)
	if err != nil {
		t.Fatal(err)
	}
	full, err := f.Query(ctx, copc.Query{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.Query(ctx, copc.Query{Fields: las.XYZ | las.Classification})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.X, full.X) || !slices.Equal(p.Z, full.Z) || !slices.Equal(p.Classification, full.Classification) {
		t.Error("the selected columns differ from a full query's")
	}
	if p.Intensity != nil || p.GPSTime != nil || p.Red != nil || p.UserData != nil {
		t.Error("columns nobody asked for are allocated")
	}
	b := f.Header().Bounds()
	mid := (b.MinX + b.MaxX) / 2
	q, err := f.Query(ctx, copc.Query{Bounds: las.Bounds{MinX: b.MinX, MaxX: mid, MinY: b.MinY, MaxY: b.MaxY, MinZ: b.MinZ, MaxZ: b.MaxZ}, Fields: las.GPSTime})
	if err != nil {
		t.Fatal(err)
	}
	if q.X != nil || q.GPSTime == nil || q.Len() == 0 || q.Len() >= full.Len() {
		t.Errorf("a query with bounds and without XYZ: %d points, X %v", q.Len(), q.X != nil)
	}
}
