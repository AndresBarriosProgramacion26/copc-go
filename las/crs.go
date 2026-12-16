package las

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

// The VLRs of a coordinate reference system.
const (
	ProjectionUserID     = "LASF_Projection"
	WKTRecordID          = 2112
	GeoKeyDirectoryID    = 34735
	GeoDoubleParamsID    = 34736
	GeoAsciiParamsID     = 34737
	geoKeyProjectedCRS   = 3072
	geoKeyGeographicCRS  = 2048
	geoKeyUserDefined    = 32767
	geoKeyDirectoryEntry = 8
)

// WKT returns the text of the OGC WKT record, or "" if there is none.
func WKT(vlrs []VLR) string {
	for i := range vlrs {
		if vlrs[i].Is(ProjectionUserID, WKTRecordID) {
			if end := bytes.IndexByte(vlrs[i].Data, 0); end >= 0 {
				return string(vlrs[i].Data[:end])
			}
			return string(vlrs[i].Data)
		}
	}
	return ""
}

// GeoKey is one entry of the GeoTIFF key directory.
type GeoKey struct {
	ID       uint16
	Location uint16
	Count    uint16
	Value    uint16
}

// GeoKeys holds the GeoTIFF records of a file.
type GeoKeys struct {
	Keys    []GeoKey
	Doubles []float64
	ASCII   string
}

// ParseGeoKeys returns the GeoTIFF records, or nil if there is no key directory.
func ParseGeoKeys(vlrs []VLR) (*GeoKeys, error) {
	var g *GeoKeys
	for i := range vlrs {
		v := &vlrs[i]
		if v.UserID != ProjectionUserID {
			continue
		}
		switch v.RecordID {
		case GeoKeyDirectoryID:
			if len(v.Data) < geoKeyDirectoryEntry {
				return nil, fmt.Errorf("las: GeoTIFF key directory of %d bytes", len(v.Data))
			}
			n := int(binary.LittleEndian.Uint16(v.Data[6:]))
			if len(v.Data) < geoKeyDirectoryEntry*(n+1) {
				return nil, fmt.Errorf("las: GeoTIFF key directory of %d bytes for %d keys", len(v.Data), n)
			}
			if g == nil {
				g = &GeoKeys{}
			}
			g.Keys = make([]GeoKey, n)
			for k := range g.Keys {
				e := v.Data[geoKeyDirectoryEntry*(k+1):]
				g.Keys[k] = GeoKey{
					ID:       binary.LittleEndian.Uint16(e),
					Location: binary.LittleEndian.Uint16(e[2:]),
					Count:    binary.LittleEndian.Uint16(e[4:]),
					Value:    binary.LittleEndian.Uint16(e[6:]),
				}
			}
		case GeoDoubleParamsID:
			if g == nil {
				g = &GeoKeys{}
			}
			g.Doubles = make([]float64, len(v.Data)/8)
			for k := range g.Doubles {
				g.Doubles[k] = math.Float64frombits(binary.LittleEndian.Uint64(v.Data[8*k:]))
			}
		case GeoAsciiParamsID:
			if g == nil {
				g = &GeoKeys{}
			}
			g.ASCII = string(v.Data)
		}
	}
	if g != nil && g.Keys == nil {
		return nil, nil
	}
	return g, nil
}

// EPSG returns the code of the projected or else the geographic CRS the keys
// name, or 0 if they name none.
func (g *GeoKeys) EPSG() int {
	var geographic int
	for _, k := range g.Keys {
		if k.Location != 0 || k.Value == 0 || k.Value == geoKeyUserDefined {
			continue
		}
		switch k.ID {
		case geoKeyProjectedCRS:
			return int(k.Value)
		case geoKeyGeographicCRS:
			geographic = int(k.Value)
		}
	}
	return geographic
}
