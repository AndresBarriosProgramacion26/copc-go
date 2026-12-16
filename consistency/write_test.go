package consistency

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/las"
	"github.com/solomonsealed/copc-go/laz"
)

// laszipSource returns the file with the points a LASzip-written file compressed:
// its uncompressed twin, or itself when the corpus kept none.
func laszipSource(answers map[string]*fileAnswer, name string) string {
	base, _, _ := strings.Cut(name, ".")
	if a, ok := answers[base+".las"]; ok && a.LASzipRead.Error == "" {
		return base + ".las"
	}
	return name
}

// isLASzip says whether LASzip wrote a corpus file.
func isLASzip(name string) bool {
	return !strings.HasPrefix(name, "trap_") && (strings.HasSuffix(name, ".laszip.laz") || strings.HasSuffix(name, ".laszip344.laz"))
}

// recordsOf reads a corpus file's records.
func recordsOf(ctx context.Context, store zarr.Store, name string) (*copc.Reader, []byte, error) {
	r, p, err := readCorpusFile(ctx, store, name, las.All)
	if err != nil {
		return nil, nil, err
	}
	records, err := p.Pack(nil, 0, p.Len())
	return r, records, err
}

// equalBounds compares a pair of bounds to the last bit but one: LASzip computes
// them with a fused multiply-add on arm64, and Go without one everywhere.
func closeFloat(a, b float64) bool {
	if a == b {
		return true
	}
	d := int64(math.Float64bits(a)) - int64(math.Float64bits(b))
	return d == 1 || d == -1
}

// compareHeaders compares two files' headers, field by field, allowing bounds the
// last bit (see closeFloat). It returns what differs.
func compareHeaders(got, want []byte) (diffs []string, ulps int) {
	if len(got) < 227 || len(want) < 227 {
		return []string{"too short"}, 0
	}
	size := int(binary.LittleEndian.Uint16(want[94:]))
	if len(got) < size {
		return []string{"too short"}, 0
	}
	for off := 0; off < size; off++ {
		if off >= 179 && off < 227 {
			continue
		}
		if got[off] != want[off] {
			diffs = append(diffs, fmt.Sprintf("header byte %d: %#x, want %#x", off, got[off], want[off]))
		}
	}
	for off := 179; off < 227; off += 8 {
		a := math.Float64frombits(binary.LittleEndian.Uint64(got[off:]))
		b := math.Float64frombits(binary.LittleEndian.Uint64(want[off:]))
		if a != b {
			if closeFloat(a, b) {
				ulps++
			} else {
				diffs = append(diffs, fmt.Sprintf("bound at byte %d: %v, want %v", off, a, b))
			}
		}
	}
	return diffs, ulps
}

// TestWriteLAZ replays the recorded corpus through checkWriteLAZ.
func TestWriteLAZ(t *testing.T) { checkWriteLAZ(t, *corpusDir, nil) }

// rewrite writes a corpus file again from the records of src, with its header, VLRs
// and LASzip record. chunks, if not nil, are its variable chunk sizes.
func rewrite(ctx context.Context, store zarr.Store, src string, ref *copc.Reader, chunks []laz.Chunk) ([]byte, error) {
	_, records, err := recordsOf(ctx, store, src)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", src, err)
	}
	h := *ref.Header()
	var vlrs []las.VLR
	var desc string
	for _, v := range ref.VLRs() {
		if v.Is(laz.UserID, laz.RecordID) {
			desc = v.Description
			continue
		}
		vlrs = append(vlrs, v)
	}
	evlrs, err := ref.EVLRs(ctx)
	if err != nil {
		return nil, err
	}
	v := ref.LASzip()
	if v == nil {
		// A file without points: its record still says how it would be written.
		if rec := laz.FindVLR(ref.VLRs()); rec != nil {
			if v, err = laz.ParseVLR(rec.Data); err != nil {
				return nil, err
			}
		}
	}
	out := &las.MemoryOutput{}
	w, err := laz.NewWriter(out, &h, vlrs, &laz.WriterOptions{VLR: v, VLRDescription: desc, EVLRs: evlrs})
	if err != nil {
		return nil, err
	}
	if chunks == nil {
		if err := w.WriteRecords(records, int(h.PointCount)); err != nil {
			return nil, err
		}
	}
	size := int(h.RecordLength)
	for _, c := range chunks {
		if err := w.WriteRecords(records[int(c.FirstPoint)*size:], int(c.Points)); err != nil {
			return nil, err
		}
		if err := w.EndChunk(); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// checkWriteLAZ writes every file LASzip wrote in a corpus again, from the same
// points, with the same header, VLRs and chunk size: the file must come out the same,
// byte for byte. Each file written is given to check, if not nil.
func checkWriteLAZ(t *testing.T, dir string, check func(name string, data []byte)) {
	answers := loadAnswers(t, dir)
	store := zarr.NewLocalStoreReadOnly(dir)
	ctx := context.Background()
	var identical, totalBytes, ulpFiles int
	for _, name := range sortedNames(answers) {
		a := answers[name]
		if !isLASzip(name) || a.LASzipRead.Error != "" {
			continue
		}
		want, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		ref, err := copc.OpenLAZ(ctx, store, name, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got, err := rewrite(ctx, store, laszipSource(answers, name), ref, nil)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		h := ref.Header()
		diffs, ulps := compareHeaders(got, want)
		if ulps > 0 {
			ulpFiles++
		}
		// laspy hands LASzip's writer the header it made, with the legacy counts of
		// LAS 1.4 at 0 whatever the format; LASzip itself fills them in for formats
		// 0 to 5, as this package does: the .laszip344 files show it.
		viaLaspy := strings.HasSuffix(name, ".laszip.laz") && h.VersionMinor == 4 && h.Format <= 5
		for _, d := range diffs {
			if !viaLaspy || !strings.HasPrefix(d, "header byte 1") {
				t.Errorf("%s: %s", name, d)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%s: wrote %d bytes, LASzip %d", name, len(got), len(want))
			continue
		}
		size := int(h.HeaderSize)
		if !bytes.Equal(got[size:], want[size:]) {
			at := size
			for got[at] == want[at] {
				at++
			}
			t.Errorf("%s: differs from LASzip's from byte %d of %d (points start at %d)", name, at, len(want), h.OffsetToPoints)
			continue
		}
		identical++
		totalBytes += len(want)
		if check != nil {
			check(name, got)
		}
	}
	if identical == 0 {
		t.Error("no file compared")
	}
	report("write laz", fmt.Sprintf("%d files written byte-identical to LASzip's (%d bytes; last bit of a bound differs in %d)", identical, totalBytes, ulpFiles))
}

// TestWriteVariableChunks writes the files lazrs wrote with variable chunks again,
// at the same boundaries. LASzip's library can't choose them from outside.
func TestWriteVariableChunks(t *testing.T) {
	answers := loadAnswers(t, *corpusDir)
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	ctx := context.Background()
	n := 0
	for _, name := range sortedNames(answers) {
		if !strings.HasSuffix(name, ".var.lazrs.laz") {
			continue
		}
		want, err := os.ReadFile(filepath.Join(*corpusDir, name))
		if err != nil {
			t.Fatal(err)
		}
		ref, err := copc.OpenLAZ(ctx, store, name, nil)
		if err != nil {
			t.Fatal(err)
		}
		chunks, err := ref.ChunkTable(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got, err := rewrite(ctx, store, laszipSource(answers, name), ref, chunks)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if diffs, _ := compareHeaders(got, want); len(diffs) > 0 {
			t.Errorf("%s: header: %v", name, diffs)
		}
		// lazrs corrupts the wave packets of formats 9 and 10 when it writes them
		// (see README.md), so these files must read back as the points they came
		// from, not as lazrs's.
		if ref.Header().Format >= 9 {
			if err := readsLike(ctx, got, store, laszipSource(answers, name)); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			n++
			continue
		}
		size := int(ref.Header().HeaderSize)
		if !bytes.Equal(got[size:], want[size:]) {
			t.Errorf("%s: differs from lazrs's", name)
			continue
		}
		n++
	}
	if n == 0 {
		t.Error("no file compared")
	}
	report("write variable chunks", fmt.Sprintf("%d files written byte-identical to lazrs's, where lazrs and LASzip agree", n))
}

// writeRandomChunks writes records with variable chunks of random sizes.
func writeRandomChunks(rng *rand.Rand, h *las.Header, records []byte) ([]byte, error) {
	out := &las.MemoryOutput{}
	header := *h
	w, err := laz.NewWriter(out, &header, nil, &laz.WriterOptions{ChunkSize: laz.VariableChunkSize})
	if err != nil {
		return nil, err
	}
	size := int(h.RecordLength)
	for left := len(records) / size; left > 0; {
		n := min(left, 1+rng.IntN(300))
		if err := w.WriteRecords(records[:n*size], n); err != nil {
			return nil, err
		}
		if err := w.EndChunk(); err != nil {
			return nil, err
		}
		records = records[n*size:]
		left -= n
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// readsLike checks that a file's bytes read as the same records as a stored file.
func readsLike(ctx context.Context, data []byte, store zarr.Store, name string) error {
	mem := zarr.NewMemoryStore()
	if err := mem.Set(ctx, "f", data); err != nil {
		return err
	}
	_, got, err := recordsOf(ctx, mem, "f")
	if err != nil {
		return err
	}
	_, want, err := recordsOf(ctx, store, name)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("the records differ")
	}
	return nil
}

// TestEncoderTraps covers what went wrong in other encoders. Legacy and extended
// classification flags can't disagree here, unlike in LASzip's API (its issue 50):
// the encoder takes records, which hold only the extended ones, and derives the
// legacy ones itself. So every combination of flags and classes must get through,
// and read back.
func TestEncoderTraps(t *testing.T) {
	for _, format := range []uint8{6, 7, 8, 9, 10} {
		p := las.NewPoints(format, 0, las.All, 16*256)
		for i := range p.Len() {
			p.X[i] = int32(i)
			p.Flags[i] = uint8(i & 15)
			p.Classification[i] = uint8(i >> 4)
			p.ScanAngle[i] = int16(i)*8 - 16000
		}
		records, err := p.Pack(nil, 0, p.Len())
		if err != nil {
			t.Fatal(err)
		}
		v, err := laz.NewVLR(format, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		enc, err := laz.NewEncoder(v)
		if err != nil {
			t.Fatal(err)
		}
		chunk, err := enc.EncodeRecords(nil, records, p.Len())
		if err != nil {
			t.Errorf("format %d: %v", format, err)
			continue
		}
		dec, err := laz.NewDecoder(v, las.All)
		if err != nil {
			t.Fatal(err)
		}
		back := make([]byte, len(records))
		if _, err := dec.DecodeRecords(back, chunk, p.Len()); err != nil {
			t.Errorf("format %d: %v", format, err)
		} else if !bytes.Equal(back, records) {
			t.Errorf("format %d: records changed", format)
		}
	}
}

// TestWriteLAS writes every uncompressed corpus file again.
func TestWriteLAS(t *testing.T) {
	answers := loadAnswers(t, *corpusDir)
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	ctx := context.Background()
	identical, refused := 0, 0
	for _, name := range sortedNames(answers) {
		a := answers[name]
		if !strings.HasSuffix(name, ".las") || strings.HasPrefix(name, "trap_") || a.LASzipRead.Error != "" {
			continue
		}
		want, err := os.ReadFile(filepath.Join(*corpusDir, name))
		if err != nil {
			t.Fatal(err)
		}
		r, records, err := recordsOf(ctx, store, name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		h := *r.Header()
		evlrs, err := r.EVLRs(ctx)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		// LAS 1.0 and 1.1 have no business with format 4, though two of golaz's
		// files do and laszip reads them. The writer refuses.
		if err := (&h).Prepare(nil); err != nil {
			refused++
			continue
		}
		out := &las.MemoryOutput{}
		w, err := las.NewWriter(out, &h, r.VLRs(), evlrs)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err := w.WriteRecords(records, int(h.PointCount)); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err := w.Close(); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(out.Data) != len(want) {
			t.Errorf("%s: wrote %d bytes, laspy %d", name, len(out.Data), len(want))
			continue
		}
		bad := false
		for i := range want {
			if out.Data[i] == want[i] {
				continue
			}
			// laspy leaves LAS 1.4's legacy counts at 0 for all formats; the
			// specification and LASzip fill them in for formats 0 to 5.
			if i >= 107 && i < 131 && h.VersionMinor == 4 {
				continue
			}
			t.Errorf("%s: differs from laspy's at byte %d of %d: %#x, want %#x", name, i, len(want), out.Data[i], want[i])
			bad = true
			break
		}
		if !bad {
			identical++
		}
	}
	if refused > 2 {
		t.Errorf("the writer refused the header of %d files", refused)
	}
	report("write las", fmt.Sprintf("%d files written byte-identical to laspy's", identical))
}
