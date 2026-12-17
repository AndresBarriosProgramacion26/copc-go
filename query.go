package copc

import (
	"context"
	"fmt"
	"math"

	"github.com/solomonsealed/copc-go/las"
	"github.com/solomonsealed/copc-go/laz"
)

// Query selects points of a COPC file. The zero value selects them all, with all
// their fields.
type Query struct {
	// Bounds keeps the points inside a box, ends included, in the file's
	// coordinates. Its zero value keeps every point.
	Bounds las.Bounds
	// Resolution stops at the level whose spacing is at most this: the file's
	// spacing halves at each level. 0 goes to the deepest level.
	Resolution float64
	// Fields says which columns to decode: only their layers are read. 0 means
	// las.All.
	Fields las.Field
}

// hasBounds reports whether the query has a spatial filter.
func (q *Query) hasBounds() bool { return q.Bounds != las.Bounds{} }

// maxLevel returns the deepest level to read, or -1 for all of them. It is what
// PDAL's readers.copc does with its resolution option, so the two compare.
func (q *Query) maxLevel(spacing float64) int32 {
	if q.Resolution <= 0 {
		return -1
	}
	depth := max(1, int(math.Ceil(math.Log2(spacing/q.Resolution)))+1)
	return int32(min(depth, math.MaxInt32)) - 1
}

// Nodes returns the entries of the nodes a query reaches, which hold points.
func (f *File) Nodes(ctx context.Context, q Query) ([]Entry, error) {
	if q.Resolution < 0 || math.IsNaN(q.Resolution) {
		return nil, fmt.Errorf("copc: resolution %v", q.Resolution)
	}
	root, entry, err := f.rootEntry(ctx)
	if err != nil {
		return nil, err
	}
	level := q.maxLevel(f.info.Spacing)
	keep := func(k Key) bool {
		if level >= 0 && k.Level > level {
			return false
		}
		return !q.hasBounds() || f.info.Cube(k).Overlaps(q.Bounds)
	}
	var nodes []Entry
	if !keep(RootKey) {
		return nil, nil
	}
	err = f.visit(ctx, root, entry, keep, func(e Entry) error {
		if e.PointCount > 0 {
			nodes = append(nodes, e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return nodes, nil
}

// Query returns the points a query selects, in columns. Node chunks are fetched
// with nearby ranges merged and decoded in parallel, and points are then filtered
// exactly against the bounds.
func (f *File) Query(ctx context.Context, q Query) (*las.Points, error) {
	nodes, err := f.Nodes(ctx, q)
	if err != nil {
		return nil, err
	}
	fields := q.Fields
	if fields == 0 {
		fields = las.All
	}
	decode := fields
	if q.hasBounds() {
		decode |= las.XYZ
	}
	p, err := f.readNodes(ctx, nodes, decode)
	if err != nil {
		return nil, err
	}
	if q.hasBounds() {
		mask := make([]bool, p.Len())
		b := q.Bounds
		for i := range mask {
			mask[i] = b.Contains(p.RealX(i), p.RealY(i), p.RealZ(i))
		}
		p.Keep(mask)
		if fields&las.XYZ == 0 {
			p.X, p.Y, p.Z = nil, nil, nil
			p.Fields &^= las.XYZ
		}
	}
	return p, nil
}

// ReadNode returns the points of one node, as Nodes or Walk found it.
func (f *File) ReadNode(ctx context.Context, e Entry, fields las.Field) (*las.Points, error) {
	if fields == 0 {
		fields = las.All
	}
	if e.PointCount <= 0 {
		return f.reader.newPoints(fields, 0), nil
	}
	return f.readNodes(ctx, []Entry{e}, fields)
}

// readNodes decodes nodes into one Points. Each node's place in the columns is
// known in advance, so goroutines write to separate parts of them.
func (f *File) readNodes(ctx context.Context, nodes []Entry, fields las.Field) (*las.Points, error) {
	var total, largest uint64
	at := make([]int, len(nodes))
	spans := make([]span, len(nodes))
	for i, e := range nodes {
		if e.Size <= 0 || int64(e.Size) > f.opts.MaxChunkBytes {
			return nil, fmt.Errorf("copc: %s: node %d-%d-%d-%d of %d bytes", f.src.key, e.Key.Level, e.Key.X, e.Key.Y, e.Key.Z, e.Size)
		}
		if e.Offset > math.MaxInt64-uint64(e.Size) {
			return nil, fmt.Errorf("copc: %s: node %d-%d-%d-%d at byte %d", f.src.key, e.Key.Level, e.Key.X, e.Key.Y, e.Key.Z, e.Offset)
		}
		if uint64(e.PointCount) > f.opts.MaxChunkPoints {
			return nil, fmt.Errorf("copc: %s: node %d-%d-%d-%d of %d points, more than the limit of %d", f.src.key, e.Key.Level, e.Key.X, e.Key.Y, e.Key.Z, e.PointCount, f.opts.MaxChunkPoints)
		}
		at[i] = int(total)
		total += uint64(e.PointCount)
		largest = max(largest, uint64(e.PointCount))
		spans[i] = span{offset: int64(e.Offset), size: int64(e.Size), index: i}
	}
	if total > f.opts.MaxPoints {
		return nil, fmt.Errorf("copc: %s: the query reaches %d points, more than the limit of %d", f.src.key, total, f.opts.MaxPoints)
	}
	// Each goroutine decodes a node's records at a time, into its part of the columns.
	workers := uint64(min(f.opts.Concurrency, len(nodes)))
	if err := f.reader.checkMemory(fields, total, min(total, workers*largest)); err != nil {
		return nil, err
	}
	p := f.reader.newPoints(fields, int(total))
	if len(nodes) == 0 {
		return p, nil
	}
	if f.reader.lazVLR == nil {
		return nil, fmt.Errorf("copc: %s: nodes hold points, and the header says there are none", f.src.key)
	}
	err := readSpans(ctx, f.src, spans, &f.opts, func() (*laz.Decoder, error) {
		return laz.NewDecoder(f.reader.lazVLR, fields)
	}, func(d *laz.Decoder, s span, chunk []byte) error {
		e := nodes[s.index]
		if _, err := d.Decode(p, at[s.index], chunk, int(e.PointCount)); err != nil {
			return fmt.Errorf("copc: %s: node %d-%d-%d-%d: %w", f.src.key, e.Key.Level, e.Key.X, e.Key.Y, e.Key.Z, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}
