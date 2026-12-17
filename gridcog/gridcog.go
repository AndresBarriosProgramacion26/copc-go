// Package gridcog writes grids as Cloud Optimized GeoTIFFs through geotiff-go, in the form
// writers.gdal gives them: one file with a band per layer, as float64, with -9999 in
// cells without a value, so that their pixels are writers.gdal's.
//
// It is a module of its own, so that only programs that write COGs depend on
// geotiff-go, which has no tag yet: see go.mod.
package gridcog

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	geotiff "github.com/solomonsealed/geotiff-go"
	"github.com/solomonsealed/geotiff-go/cog"
	"github.com/solomonsealed/geotiff-go/geokeys"
	zarr "github.com/solomonsealed/zarr-go"

	"github.com/solomonsealed/copc-go/grid"
)

// NoData is what a cell without a value holds, as in writers.gdal by default.
const NoData = -9999.0

// ErrNoCode says that a WKT has no EPSG code for its horizontal part. GeoTIFF names a
// coordinate reference system by its keys, and making those from a definition takes a
// database this module does not have. Pass no WKT to Spec, and set the Spec's EPSG or
// GeoKeys.
var ErrNoCode = errors.New("gridcog: the coordinate reference system has no EPSG code")

// Write writes layers as a COG with the coordinate reference system of a WKT string, or
// none if it is empty.
func Write(ctx context.Context, out cog.Output, f grid.Frame, layers []grid.Layer, wkt string) error {
	spec, err := Spec(f, layers, wkt)
	if err != nil {
		return err
	}
	return cog.Write(ctx, out, spec, Source(f, layers))
}

// Spec describes a COG of layers on a frame, with a band named after each layer:
// Deflate with the floating-point predictor, and overviews that average the cells with
// values. Change what you like, and pass it to cog.Write with Source.
func Spec(f grid.Frame, layers []grid.Layer, wkt string) (cog.Spec, error) {
	if err := check(f, layers); err != nil {
		return cog.Spec{}, err
	}
	gt := f.Transform()
	spec := cog.Spec{
		Width: f.Width, Height: f.Height, Bands: len(layers), DataType: "float64",
		Compress: cog.Deflate, Predictor: cog.FloatingPoint,
		NoData:    NoData,
		Transform: [6]float64{gt[2], gt[0], gt[1], gt[5], gt[3], gt[4]},
		Overviews: cog.Overviews{Resampling: cog.Average},
	}
	for _, l := range layers {
		spec.BandInfo = append(spec.BandInfo, cog.BandInfo{Description: l.Name})
	}
	if wkt != "" {
		keys, err := geoKeys(wkt)
		if err != nil {
			return cog.Spec{}, err
		}
		spec.GeoKeys = keys
	}
	return spec, nil
}

// Source gives cog.Write the pixels of layers on a frame: NaN becomes NoData, and a
// cell without points counts 0, as in writers.gdal.
func Source(f grid.Frame, layers []grid.Layer) cog.Source {
	return source{f, layers}
}

type source struct {
	frame  grid.Frame
	layers []grid.Layer
}

// Levels has the writer build the overviews.
func (s source) Levels() []cog.Size { return nil }

func (s source) Read(_ context.Context, level int, w geotiff.Window) (*zarr.NDArray, error) {
	if err := check(s.frame, s.layers); err != nil {
		return nil, err
	}
	if level != 0 {
		return nil, fmt.Errorf("gridcog: a grid has no overview %d", level)
	}
	if w.Col < 0 || w.Row < 0 || w.Width <= 0 || w.Height <= 0 || w.Col+w.Width > s.frame.Width || w.Row+w.Height > s.frame.Height {
		return nil, fmt.Errorf("gridcog: window %+v outside %d by %d cells", w, s.frame.Width, s.frame.Height)
	}
	out := make([]float64, 0, len(s.layers)*w.Width*w.Height)
	for _, l := range s.layers {
		for row := w.Row; row < w.Row+w.Height; row++ {
			start := row*s.frame.Width + w.Col
			if l.Counts != nil {
				for _, n := range l.Counts[start : start+w.Width] {
					out = append(out, float64(n))
				}
				continue
			}
			for _, v := range l.Values[start : start+w.Width] {
				if math.IsNaN(v) {
					v = NoData
				}
				out = append(out, v)
			}
		}
	}
	return zarr.FromSlice([]uint64{uint64(len(s.layers)), uint64(w.Height), uint64(w.Width)}, out)
}

func check(f grid.Frame, layers []grid.Layer) error {
	if f.Width <= 0 || f.Height <= 0 {
		return fmt.Errorf("gridcog: a frame of %d by %d cells", f.Width, f.Height)
	}
	if len(layers) == 0 {
		return errors.New("gridcog: no layers")
	}
	cells := f.Width * f.Height
	for _, l := range layers {
		n := len(l.Values)
		if l.Counts != nil {
			n = len(l.Counts)
		}
		if n != cells {
			return fmt.Errorf("gridcog: layer %q has %d cells of %d", l.Name, n, cells)
		}
	}
	return nil
}

// geoKeys returns the keys GDAL writes for a WKT string that names its coordinate
// reference system by EPSG code. A vertical part makes it GeoTIFF 1.1 with the compound's
// name as the citation, as in GDAL. Where that part has no code, GDAL finds one in PROJ's
// database; here it is user-defined, with its name and what it says of its datum and unit.
func geoKeys(wkt string) (*geokeys.Directory, error) {
	root, rest, err := parseWKT(wkt, 0)
	if err != nil {
		return nil, fmt.Errorf("gridcog: the coordinate reference system: %w", err)
	}
	if strings.TrimSpace(rest) != "" {
		return nil, errors.New("gridcog: the coordinate reference system: text after the WKT")
	}
	if root.key == "BOUNDCRS" {
		source := root.child("SOURCECRS")
		if source == nil || len(source.nodes) == 0 {
			return nil, errors.New("gridcog: the coordinate reference system: BOUNDCRS without SOURCECRS")
		}
		root = source.nodes[0]
	}
	horizontal, vertical := root, (*wktNode)(nil)
	if root.key == "COMPD_CS" || root.key == "COMPOUNDCRS" {
		horizontal = nil
		for _, n := range root.nodes {
			switch n.key {
			case "VERT_CS", "VERTCRS", "VERTICALCRS":
				vertical = n
			case "PROJCS", "GEOGCS", "PROJCRS", "PROJECTEDCRS", "GEOGCRS", "GEOGRAPHICCRS", "GEODCRS", "GEODETICCRS":
				horizontal = n
			}
		}
		if horizontal == nil {
			return nil, ErrNoCode
		}
	}
	code, ok := horizontal.epsg()
	if !ok {
		return nil, ErrNoCode
	}
	version := geokeys.V10
	if vertical != nil {
		version = geokeys.V11
	}
	dir, err := geokeys.ForEPSG(code, version)
	if err != nil {
		return nil, fmt.Errorf("gridcog: %w: set the Spec's GeoKeys", err)
	}
	if vertical == nil {
		return dir, nil
	}
	setKey(dir, geokeys.Key{ID: geokeys.GTCitation, ASCII: citation(root.name()), IsASCII: true})
	if code, ok := vertical.epsg(); ok && code <= math.MaxUint16 {
		setKey(dir, geokeys.Key{ID: geokeys.VerticalCRS, Short: []uint16{uint16(code)}})
		return dir, nil
	}
	setKey(dir, geokeys.Key{ID: geokeys.VerticalCRS, Short: []uint16{geokeys.UserDefined}})
	setKey(dir, geokeys.Key{ID: geokeys.VerticalCitation, ASCII: citation(vertical.name()), IsASCII: true})
	for _, n := range vertical.nodes {
		switch n.key {
		case "VERT_DATUM", "VDATUM", "VERTICALDATUM":
			if code, ok := n.epsg(); ok && code <= math.MaxUint16 {
				setKey(dir, geokeys.Key{ID: geokeys.VerticalDatum, Short: []uint16{uint16(code)}})
			}
		case "UNIT", "LENGTHUNIT":
			if code, ok := unitCode(n); ok {
				setKey(dir, geokeys.Key{ID: geokeys.VerticalUnits, Short: []uint16{code}})
			}
		}
	}
	return dir, nil
}

// setKey sets a key, replacing one the table gave. It holds a few codes' own keys.
func setKey(dir *geokeys.Directory, k geokeys.Key) {
	for i := range dir.Keys {
		if dir.Keys[i].ID == k.ID {
			dir.Keys[i] = k
			return
		}
	}
	dir.Keys = append(dir.Keys, k)
}

// citation makes a name safe for GeoKeys' strings, which "|" ends.
func citation(name string) string {
	return strings.ReplaceAll(name, "|", "/")
}

// unitCode returns a unit's EPSG code, from its factor if it does not say.
func unitCode(unit *wktNode) (uint16, bool) {
	if code, ok := unit.epsg(); ok && code <= math.MaxUint16 {
		return uint16(code), true
	}
	if len(unit.values) < 2 {
		return 0, false
	}
	factor, err := strconv.ParseFloat(unit.values[1], 64)
	if err != nil {
		return 0, false
	}
	for _, u := range []struct {
		code   uint16
		factor float64
	}{{9001, 1}, {9002, 0.3048}, {9003, 1200.0 / 3937}} {
		if math.Abs(factor-u.factor) < 1e-9 {
			return u.code, true
		}
	}
	return 0, false
}

// wktNode is a node of a WKT string: a keyword, and in its brackets strings, numbers and
// other nodes.
type wktNode struct {
	key    string
	values []string
	nodes  []*wktNode
}

func (n *wktNode) name() string {
	if len(n.values) > 0 {
		return n.values[0]
	}
	return ""
}

func (n *wktNode) child(key string) *wktNode {
	for _, c := range n.nodes {
		if c.key == key {
			return c
		}
	}
	return nil
}

// epsg returns the node's own EPSG code, not one of its children's.
func (n *wktNode) epsg() (int, bool) {
	for _, c := range n.nodes {
		if (c.key == "AUTHORITY" || c.key == "ID") && len(c.values) >= 2 && strings.EqualFold(c.values[0], "EPSG") {
			code, err := strconv.Atoi(c.values[1])
			return code, err == nil && code > 0
		}
	}
	return 0, false
}

// maxWKTDepth is far deeper than any coordinate reference system: a file's WKT must not
// be able to overflow the stack, which can't be recovered from.
const maxWKTDepth = 32

// parseWKT parses a node, and returns what follows it.
func parseWKT(s string, depth int) (*wktNode, string, error) {
	if depth > maxWKTDepth {
		return nil, "", errors.New("WKT nested too deeply")
	}
	open := strings.IndexAny(s, "[(")
	if open < 0 {
		return nil, "", errors.New("not WKT")
	}
	n := &wktNode{key: strings.ToUpper(strings.TrimSpace(s[:open]))}
	if n.key == "" || strings.ContainsAny(n.key, ` ,"])`) {
		return nil, "", errors.New("not WKT")
	}
	s = s[open+1:]
	for {
		s = strings.TrimLeft(s, " \t\r\n,")
		switch {
		case s == "":
			return nil, "", errors.New("WKT ends too soon")
		case s[0] == ']' || s[0] == ')':
			return n, s[1:], nil
		case s[0] == '"':
			var text strings.Builder
			i := 1
			for {
				if i >= len(s) {
					return nil, "", errors.New("WKT ends in a string")
				}
				if s[i] == '"' {
					if i+1 >= len(s) || s[i+1] != '"' {
						break
					}
					i++ // a doubled quote is one quote
				}
				text.WriteByte(s[i])
				i++
			}
			n.values = append(n.values, text.String())
			s = s[i+1:]
		default:
			end := strings.IndexAny(s, ",[]()")
			if end < 0 {
				return nil, "", errors.New("WKT ends too soon")
			}
			if s[end] == '[' || s[end] == '(' {
				c, rest, err := parseWKT(s, depth+1)
				if err != nil {
					return nil, "", err
				}
				n.nodes = append(n.nodes, c)
				s = rest
				continue
			}
			n.values = append(n.values, strings.TrimSpace(s[:end]))
			s = s[end:]
		}
	}
}
