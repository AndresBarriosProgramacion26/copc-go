package laz

import (
	"fmt"

	"github.com/solomonsealed/copc-go/laz/internal/codec"
)

// Encoder encodes the points of one chunk at a time. It reuses its state between
// chunks, so a program encoding in parallel uses one per goroutine.
type Encoder struct {
	w *codec.ChunkWriter
}

// NewEncoder returns an encoder for a LASzip record, which must use a chunked
// compressor: LASzip no longer writes the unchunked one.
func NewEncoder(v *VLR) (*Encoder, error) {
	w, err := codec.NewChunkWriter(v.codec())
	if err != nil {
		return nil, fmt.Errorf("laz: %w", err)
	}
	return &Encoder{w: w}, nil
}

// RecordLength returns the size of a record.
func (e *Encoder) RecordLength() int { return e.w.RecordSize() }

// EncodeRecords appends to dst the chunk holding n records, in their layout on
// disk.
func (e *Encoder) EncodeRecords(dst, records []byte, n int) ([]byte, error) {
	return e.w.Encode(dst, records, n)
}
