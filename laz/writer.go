package laz

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/solomonsealed/copc-go/las"
)

// WriterOptions are the options of a Writer. The zero value writes what LASzip
// writes by default, with a description of its own in the LASzip record.
type WriterOptions struct {
	// ChunkSize is the number of points per chunk: DefaultChunkSize if 0, or
	// VariableChunkSize for chunks that end when EndChunk says.
	ChunkSize uint32
	// VLR replaces the LASzip record NewVLR would make: for a chunk size and items
	// it must agree with the header.
	VLR *VLR
	// VLRDescription is the description of the LASzip record.
	VLRDescription string
	// EVLRs follow the chunk table, in LAS 1.4 only.
	EVLRs []las.VLR
}

// DefaultVLRDescription is the description of the LASzip record this package writes.
const DefaultVLRDescription = "copc-go"

// Writer writes a LAZ file front to back: its header and VLRs, its chunks, the
// chunk table and its EVLRs, then patches what it knows only at the end. For the
// same points and chunks, the point data is what LASzip writes, byte for byte.
type Writer struct {
	out       las.Output
	h         las.Header
	vlr       *VLR
	vlrs      []las.VLR
	enc       *Encoder
	evlrs     []las.VLR
	inv       las.Inventory
	pos       int64
	chunks    []Chunk
	pending   []byte // records of the chunk under way
	pendingN  int
	encoded   []byte
	closed    bool
	finished  bool
	table     int64
	recordLen int
}

// NewWriter starts a LAZ file with a header and VLRs. It adds the LASzip record last,
// as LASzip does, or puts its data in a VLR with its identifiers if one is there.
// The header's offsets, VLR count, counts and bounds are filled in; RecordLength must
// hold the format's fields and any extra bytes.
func NewWriter(out las.Output, h *las.Header, vlrs []las.VLR, opts *WriterOptions) (*Writer, error) {
	var o WriterOptions
	if opts != nil {
		o = *opts
	}
	w := &Writer{out: out, h: *h, evlrs: o.EVLRs, recordLen: int(h.RecordLength)}
	w.h.Compressed = true
	if len(o.EVLRs) > 0 && w.h.VersionMinor < 4 {
		return nil, fmt.Errorf("laz: EVLRs in a LAS 1.%d file", w.h.VersionMinor)
	}
	extra := int(h.RecordLength) - las.MinRecordLength(h.Format)
	v := o.VLR
	if v == nil {
		var err error
		if v, err = NewVLR(h.Format, extra, o.ChunkSize); err != nil {
			return nil, err
		}
	}
	if v.RecordLength() != int(h.RecordLength) {
		return nil, fmt.Errorf("laz: LASzip items add up to %d bytes, in records of %d", v.RecordLength(), h.RecordLength)
	}
	w.vlr = v
	enc, err := NewEncoder(v)
	if err != nil {
		return nil, err
	}
	w.enc = enc
	record, err := v.Marshal()
	if err != nil {
		return nil, fmt.Errorf("laz: %w", err)
	}
	desc := o.VLRDescription
	if desc == "" {
		desc = DefaultVLRDescription
	}
	w.vlrs = append([]las.VLR(nil), vlrs...)
	placed := false
	for i := range w.vlrs {
		if w.vlrs[i].Is(UserID, RecordID) {
			w.vlrs[i].Data = record
			placed = true
		}
	}
	if !placed {
		w.vlrs = append(w.vlrs, las.VLR{UserID: UserID, RecordID: RecordID, Description: desc, Data: record})
	}
	if err := w.h.Prepare(w.vlrs); err != nil {
		return nil, err
	}
	w.inv.Format = w.h.Format
	start, err := w.start(-1)
	if err != nil {
		return nil, err
	}
	if _, err := out.Write(start); err != nil {
		return nil, err
	}
	w.pos = int64(len(start))
	return w, nil
}

// start returns the file's bytes up to the first chunk, with the pointer to the
// chunk table.
func (w *Writer) start(table int64) ([]byte, error) {
	data := w.h.Marshal()
	for _, v := range w.vlrs {
		var err error
		if data, err = las.AppendVLR(data, v); err != nil {
			return nil, err
		}
	}
	return binary.LittleEndian.AppendUint64(data, uint64(table)), nil
}

// UpdateVLR replaces the data of a VLR with data of the same size, for what a program
// knows only at the end. It takes effect at Close.
func (w *Writer) UpdateVLR(userID string, recordID uint16, data []byte) error {
	for i := range w.vlrs {
		if w.vlrs[i].Is(userID, recordID) {
			if len(data) != len(w.vlrs[i].Data) {
				return fmt.Errorf("laz: VLR %q, %d takes %d bytes, not %d", userID, recordID, len(w.vlrs[i].Data), len(data))
			}
			w.vlrs[i].Data = data
			return nil
		}
	}
	return fmt.Errorf("laz: no VLR %q, %d", userID, recordID)
}

// ErrFinished is returned by a writer given points after FinishPoints.
var ErrFinished = errors.New("laz: the points are finished")

// open reports whether the writer still takes points.
func (w *Writer) open() error {
	if w.closed {
		return las.ErrClosed
	}
	if w.finished {
		return ErrFinished
	}
	return nil
}

// WritePoints writes points, packing their columns into records.
func (w *Writer) WritePoints(p *las.Points) error {
	if err := w.h.CheckPoints(p); err != nil {
		return err
	}
	records, err := p.Pack(nil, 0, p.Len())
	if err != nil {
		return err
	}
	return w.WriteRecords(records, p.Len())
}

// WriteRecords writes n records, in their layout on disk.
func (w *Writer) WriteRecords(records []byte, n int) error {
	if err := w.open(); err != nil {
		return err
	}
	if len(records) < n*w.recordLen {
		return fmt.Errorf("laz: %d records of %d bytes in %d bytes", n, w.recordLen, len(records))
	}
	if err := w.h.CheckCount(w.inv.Count + uint64(n)); err != nil {
		return err
	}
	w.inv.AddRecords(records, n, w.recordLen)
	for n > 0 {
		take := n
		if !w.vlr.Variable() {
			take = min(n, int(w.vlr.ChunkSize)-w.pendingN)
		}
		w.pending = append(w.pending, records[:take*w.recordLen]...)
		w.pendingN += take
		records = records[take*w.recordLen:]
		n -= take
		if !w.vlr.Variable() && w.pendingN == int(w.vlr.ChunkSize) {
			if err := w.flushChunk(); err != nil {
				return err
			}
		}
	}
	return nil
}

// EndChunk ends the chunk under way. Only variable chunks may end when a program
// wants; a chunk without points does not count.
func (w *Writer) EndChunk() error {
	if err := w.open(); err != nil {
		return err
	}
	if !w.vlr.Variable() {
		return errors.New("laz: only variable chunks can end early")
	}
	return w.flushChunk()
}

// flushChunk encodes the records under way as one chunk.
func (w *Writer) flushChunk() error {
	if w.pendingN == 0 {
		return nil
	}
	var err error
	w.encoded, err = w.enc.EncodeRecords(w.encoded[:0], w.pending, w.pendingN)
	if err != nil {
		return err
	}
	if err := w.writeChunk(w.encoded, uint64(w.pendingN)); err != nil {
		return err
	}
	w.pending, w.pendingN = w.pending[:0], 0
	return nil
}

func (w *Writer) writeChunk(chunk []byte, points uint64) error {
	if _, err := w.out.Write(chunk); err != nil {
		return err
	}
	var first uint64
	if n := len(w.chunks); n > 0 {
		first = w.chunks[n-1].FirstPoint + w.chunks[n-1].Points
	}
	w.chunks = append(w.chunks, Chunk{Offset: w.pos, Size: int64(len(chunk)), FirstPoint: first, Points: points})
	w.pos += int64(len(chunk))
	return nil
}

// WriteChunk writes a chunk some Encoder encoded, ending the chunk under way
// first. inv describes its points; it is merged into the header's. This lets a
// program encode chunks in parallel, and needs variable chunks.
func (w *Writer) WriteChunk(chunk []byte, inv *las.Inventory) error {
	if err := w.open(); err != nil {
		return err
	}
	if !w.vlr.Variable() {
		return errors.New("laz: chunks encoded elsewhere need variable chunks")
	}
	if err := w.flushChunk(); err != nil {
		return err
	}
	w.inv.Merge(inv)
	return w.writeChunk(chunk, inv.Count)
}

// Chunks returns the chunks written so far.
func (w *Writer) Chunks() []Chunk { return w.chunks }

// Position returns how many bytes of the file are written, the next chunk's offset.
func (w *Writer) Position() int64 { return w.pos }

// Inventory returns what the writer knows about the points written so far.
func (w *Writer) Inventory() *las.Inventory { return &w.inv }

// FinishPoints writes the last chunk and the chunk table, and returns the position
// after them, where EVLRs go: a program whose EVLRs hold offsets needs to know it.
func (w *Writer) FinishPoints() (int64, error) {
	if w.closed {
		return 0, las.ErrClosed
	}
	if w.finished {
		return w.pos, nil
	}
	if err := w.flushChunk(); err != nil {
		return 0, err
	}
	table, err := AppendChunkTable(nil, w.chunks, w.vlr.Variable())
	if err != nil {
		return 0, err
	}
	if _, err := w.out.Write(table); err != nil {
		return 0, err
	}
	w.table = w.pos
	w.pos += int64(len(table))
	w.finished = true
	return w.pos, nil
}

// AddEVLR adds an EVLR to the ones the options gave.
func (w *Writer) AddEVLR(v las.VLR) error {
	if w.closed {
		return las.ErrClosed
	}
	if w.h.VersionMinor < 4 {
		return fmt.Errorf("laz: EVLRs in a LAS 1.%d file", w.h.VersionMinor)
	}
	w.evlrs = append(w.evlrs, v)
	return nil
}

// Close writes whatever is left: the last chunk, the chunk table and the EVLRs. It
// then patches the start of the file. It does not close the output.
func (w *Writer) Close() error {
	if w.closed {
		return las.ErrClosed
	}
	if _, err := w.FinishPoints(); err != nil {
		return err
	}
	w.closed = true
	if len(w.evlrs) > 0 {
		var data []byte
		for _, v := range w.evlrs {
			data = las.AppendEVLR(data, v)
		}
		if uint64(len(w.evlrs)) > math.MaxUint32 {
			return fmt.Errorf("laz: %d EVLRs", len(w.evlrs))
		}
		w.h.EVLRStart = uint64(w.pos)
		w.h.EVLRCount = uint32(len(w.evlrs))
		if _, err := w.out.Write(data); err != nil {
			return err
		}
		w.pos += int64(len(data))
	}
	w.inv.Apply(&w.h)
	start, err := w.start(w.table)
	if err != nil {
		return err
	}
	return w.out.PatchStart(start)
}
