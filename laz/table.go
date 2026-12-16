package laz

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/solomonsealed/copc-go/laz/internal/codec"
)

// Chunk locates the compressed points of one chunk in a file.
type Chunk struct {
	// Offset is the byte offset of the chunk in the file.
	Offset int64
	// Size is the number of bytes it takes.
	Size int64
	// FirstPoint is the index of its first point in the file.
	FirstPoint uint64
	// Points is the number of points in it.
	Points uint64
}

// ErrBadChunkTable marks a chunk table LASzip gives up on and carries on without:
// with fixed chunks it goes through the points one chunk after another, and with
// variable chunks nothing says where they end. Other errors, such as a table cut
// short, are final.
var ErrBadChunkTable = errors.New("laz: bad chunk table")

// TableHeaderSize is the size of a chunk table's version and count.
const TableHeaderSize = 8

// ParseChunkTableHeader returns the count of a chunk table from its first 8 bytes.
func ParseChunkTableHeader(table []byte) (int64, error) {
	if len(table) < TableHeaderSize {
		return 0, fmt.Errorf("laz: chunk table cut short at %d bytes", len(table))
	}
	if version := binary.LittleEndian.Uint32(table); version != 0 {
		return 0, fmt.Errorf("%w: version %d", ErrBadChunkTable, version)
	}
	return int64(binary.LittleEndian.Uint32(table[4:])), nil
}

// ParseChunkTable parses a chunk table from its first byte. firstChunk is the offset of
// the first chunk in the file, tableStart that of the table, and pointCount the file's
// points. maxChunks, if not 0, limits the entries it will read.
//
// An entry can take less than a byte in the table, so its size can't bound the entry
// count; but each chunk takes at least a byte in the file. Entries past the file's points
// are checked, as LASzip checks them, and not kept: a table can claim any number.
func ParseChunkTable(table []byte, v *VLR, firstChunk, tableStart int64, pointCount uint64, maxChunks int) ([]Chunk, error) {
	n, err := ParseChunkTableHeader(table)
	if err != nil {
		return nil, err
	}
	if span := tableStart - firstChunk; n > span {
		return nil, fmt.Errorf("laz: %d chunks in %d bytes", n, span)
	}
	if maxChunks > 0 && n > int64(maxChunks) {
		return nil, fmt.Errorf("laz: %d chunks, more than the limit of %d", n, maxChunks)
	}
	if n == 0 {
		if pointCount != 0 {
			return nil, fmt.Errorf("%w: no chunks for %d points", ErrBadChunkTable, pointCount)
		}
		return nil, nil
	}
	reader, err := codec.NewChunkTableReader(table[TableHeaderSize:], v.Variable())
	if err != nil {
		return nil, tableError(err)
	}
	var chunks []Chunk
	offset := firstChunk
	var point uint64
	for i := int64(0); i < n; i++ {
		c, size, err := reader.Next()
		if err != nil {
			return nil, tableError(err)
		}
		// LASzip keeps sizes as signed numbers, and a chunk that does not advance
		// makes it drop the table. It then adds up its chunk starts a second time
		// and so finds the next chunk in the wrong place: only a file of one chunk
		// survives this.
		if int32(size) <= 0 {
			if !v.Variable() && pointCount <= uint64(v.ChunkSize) {
				return nil, fmt.Errorf("%w: chunk %d takes %d bytes", ErrBadChunkTable, i, int32(size))
			}
			return nil, fmt.Errorf("laz: chunk table: chunk %d takes %d bytes", i, int32(size))
		}
		if offset+int64(size) > tableStart {
			return nil, fmt.Errorf("laz: chunk %d at byte %d of %d bytes passes the table at %d", i, offset, size, tableStart)
		}
		count := uint64(v.ChunkSize)
		if v.Variable() {
			count = uint64(c)
		}
		count = min(count, pointCount-min(point, pointCount))
		if count > 0 || i == 0 {
			chunks = append(chunks, Chunk{Offset: offset, Size: int64(size), FirstPoint: point, Points: count})
		}
		offset += int64(size)
		point += count
	}
	if point < pointCount {
		return nil, fmt.Errorf("%w: its %d chunks hold %d points of %d", ErrBadChunkTable, n, point, pointCount)
	}
	return chunks, nil
}

// tableError says which failures of a table's entries are final: running out of bytes.
func tableError(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("laz: chunk table: %w", err)
	}
	return fmt.Errorf("%w: %v", ErrBadChunkTable, err)
}

// AppendChunkTable appends a chunk table to dst: its version, its count and its
// arithmetic-coded entries. Point counts are written for variable chunks only.
func AppendChunkTable(dst []byte, chunks []Chunk, variable bool) ([]byte, error) {
	dst = binary.LittleEndian.AppendUint32(dst, 0)
	dst = binary.LittleEndian.AppendUint32(dst, uint32(len(chunks)))
	if len(chunks) == 0 {
		return dst, nil
	}
	sizes := make([]uint32, len(chunks))
	var counts []uint32
	if variable {
		counts = make([]uint32, len(chunks))
	}
	for i, c := range chunks {
		if c.Size > int64(^uint32(0)) || c.Points > uint64(^uint32(0)) {
			return nil, fmt.Errorf("laz: chunk %d of %d bytes and %d points is too large for a chunk table", i, c.Size, c.Points)
		}
		sizes[i] = uint32(c.Size)
		if variable {
			counts[i] = uint32(c.Points)
		}
	}
	return codec.EncodeChunkTable(dst, counts, sizes)
}
