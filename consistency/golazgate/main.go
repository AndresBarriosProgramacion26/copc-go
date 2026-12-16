// Command golazgate runs golaz over the corpus, both ways, and reports how it
// compares with LASzip and lazrs. It is the evidence for the Phase 1 gate in
// DECISIONS.md, and a separate module so that the library does not depend on
// golaz.
//
//	go run . -corpus ../testdata/corpus
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mfbonfigli/golaz"
)

type read struct {
	Error   string `json:"error"`
	Points  int    `json:"points"`
	Records string `json:"records"`
}

type laszip struct {
	Compressor int      `json:"compressor"`
	Version    []int    `json:"version"`
	ChunkSize  uint32   `json:"chunk_size"`
	Items      [][3]int `json:"items"`
}

type answer struct {
	File       string  `json:"file"`
	LASzip     *laszip `json:"laszip"`
	LASzipRead read    `json:"laszip_read"`
	LazrsRead  read    `json:"lazrs_read"`
	Offset     uint32  `json:"offset_to_points"`
}

func main() {
	corpus := flag.String("corpus", "../testdata/corpus", "corpus directory")
	verbose := flag.Bool("v", false, "list every file that differs")
	refs := flag.String("refs", "", "JSON of real files with the digest of their records, compared and timed instead of the corpus")
	flag.Parse()

	if *refs != "" {
		public(*refs)
		return
	}

	raw, err := os.ReadFile(filepath.Join(*corpus, "answers.json"))
	if err != nil {
		fatal(err)
	}
	answers := map[string]answer{}
	if err := json.Unmarshal(raw, &answers); err != nil {
		fatal(err)
	}
	names := make([]string, 0, len(answers))
	for n := range answers {
		names = append(names, n)
	}
	sort.Strings(names)

	decode(*corpus, names, answers, *verbose)
	encode(*corpus, names, answers, *verbose)
}

// public compares golaz with the references on real files, timing the reads.
func public(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		fatal(err)
	}
	var files map[string]struct {
		Records string  `json:"records"`
		Points  float64 `json:"points"`
		Lazrs   float64 `json:"lazrs_seconds"`
		LASzip  float64 `json:"laszip_seconds"`
		Par     float64 `json:"lazrs_parallel_seconds"`
	}
	if err := json.Unmarshal(raw, &files); err != nil {
		fatal(err)
	}
	for name, f := range files {
		start := time.Now()
		digest, n, err := decodeAll(name)
		took := time.Since(start).Seconds()
		fmt.Printf("%s: %d points in %.1fs (%.2f M/s; lazrs %.1fs, lazrs parallel %.1fs, LASzip %.1fs): identical to LASzip: %v, err: %v\n",
			filepath.Base(name), n, took, float64(n)/took/1e6, f.Lazrs, f.Par, f.LASzip, digest == f.Records, err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "golazgate:", err)
	os.Exit(1)
}

// decodeAll reads a file with golaz and returns the digest of its records.
func decodeAll(path string) (digest string, count uint64, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	r, err := golaz.OpenReader(bytes.NewReader(data), golaz.WithCompatibilityMode(false))
	if err != nil {
		return "", 0, err
	}
	defer r.Close()
	h := sha256.New()
	var p golaz.Point
	for {
		err := r.Scan(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", count, err
		}
		h.Write(p.Raw())
		count++
	}
	if count != r.NumPoints() {
		return "", count, fmt.Errorf("read %d of %d points", count, r.NumPoints())
	}
	return hex.EncodeToString(h.Sum(nil))[:24], count, nil
}

// decode compares golaz's reads with both references.
func decode(corpus string, names []string, answers map[string]answer, verbose bool) {
	type tally struct{ same, differ, bothRefuse, goRefuses, goReads int }
	var t tally
	var notes []string
	for _, name := range names {
		a := answers[name]
		digest, n, err := decodeAll(filepath.Join(corpus, name))
		ref := a.LASzipRead
		switch {
		case ref.Error != "" && err != nil:
			t.bothRefuse++
		case ref.Error != "":
			t.goReads++
			notes = append(notes, fmt.Sprintf("LASzip refuses, golaz reads %d points: %s (LASzip: %s; lazrs: %q)", n, name, short(ref.Error), short(a.LazrsRead.Error)))
		case err != nil:
			t.goRefuses++
			notes = append(notes, fmt.Sprintf("golaz refuses what LASzip reads: %s: %v", name, err))
		case digest != ref.Records:
			t.differ++
			notes = append(notes, fmt.Sprintf("records differ from LASzip: %s", name))
		default:
			t.same++
		}
	}
	fmt.Printf("decode: %d files: %d identical to LASzip, %d differ, %d both refuse, %d golaz refuses alone, %d golaz reads alone\n",
		len(names), t.same, t.differ, t.bothRefuse, t.goRefuses, t.goReads)
	if verbose || len(notes) < 60 {
		for _, n := range notes {
			fmt.Println("  " + n)
		}
	}
}

func short(s string) string {
	if len(s) > 70 {
		return s[:70]
	}
	return s
}

// memFile is the seekable output a golaz Writer needs.
type memFile struct {
	data []byte
	pos  int64
}

func (m *memFile) Write(p []byte) (int, error) {
	end := m.pos + int64(len(p))
	if end > int64(len(m.data)) {
		m.data = append(m.data, make([]byte, end-int64(len(m.data)))...)
	}
	copy(m.data[m.pos:], p)
	m.pos = end
	return len(p), nil
}

func (m *memFile) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		m.pos = off
	case io.SeekCurrent:
		m.pos += off
	case io.SeekEnd:
		m.pos = int64(len(m.data)) + off
	}
	return m.pos, nil
}

// reencode writes the points of an uncompressed file with golaz at a chunk size.
func reencode(path string, chunkSize uint32) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	r, err := golaz.OpenReader(bytes.NewReader(data), golaz.WithCompatibilityMode(false))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	h := r.Header()
	minor := h.VersionMinor
	if minor < 2 {
		minor = 2 // golaz does not write 1.0 or 1.1; the points are unaffected
	}
	dest := &memFile{}
	base := map[uint8]uint16{0: 20, 1: 28, 2: 26, 3: 34, 4: 57, 5: 63, 6: 30, 7: 36, 8: 38, 9: 59, 10: 67}[h.PointDataFormat]
	w, err := golaz.NewWriter(dest, golaz.WriterHeader{
		VersionMinor:   minor,
		PointFormat:    h.PointDataFormat,
		ExtraByteCount: h.PointDataRecordLength - base,
		ScaleX:         h.ScaleX, ScaleY: h.ScaleY, ScaleZ: h.ScaleZ,
		OffsetX: h.OffsetX, OffsetY: h.OffsetY, OffsetZ: h.OffsetZ,
		VLRs: r.VLRs(),
	}, golaz.WithCompression(true), golaz.WithChunkSize(chunkSize))
	if err != nil {
		return nil, err
	}
	for {
		p, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if err := w.WritePoint(p); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return dest.data, nil
}

// section returns the chunks and chunk table of a LAZ file, without the pointer
// to the table, whose value depends on the size of the VLRs before it.
func section(data []byte) ([]byte, error) {
	if len(data) < 227 {
		return nil, fmt.Errorf("short file")
	}
	offset := binary.LittleEndian.Uint32(data[96:])
	if int(offset)+8 > len(data) {
		return nil, fmt.Errorf("no points")
	}
	end := len(data)
	if data[25] >= 4 {
		if evlr := binary.LittleEndian.Uint64(data[235:]); evlr != 0 && binary.LittleEndian.Uint32(data[243:]) != 0 {
			end = int(evlr)
		}
	}
	return data[offset+8 : end], nil
}

// encode compares golaz's output with every file LASzip wrote from the same points.
func encode(corpus string, names []string, answers map[string]answer, verbose bool) {
	var same, differ, failed, skipped int
	var notes []string
	for _, name := range names {
		a := answers[name]
		if a.LASzip == nil || !(strings.HasSuffix(name, ".laszip.laz") || strings.HasSuffix(name, ".laszip344.laz")) {
			continue
		}
		base, _, _ := strings.Cut(name, ".")
		src := filepath.Join(corpus, base+".las")
		if _, err := os.Stat(src); err != nil {
			skipped++
			continue
		}
		out, err := reencode(src, a.LASzip.ChunkSize)
		if err != nil {
			failed++
			notes = append(notes, fmt.Sprintf("golaz cannot write %s: %v", name, err))
			continue
		}
		ref, err := os.ReadFile(filepath.Join(corpus, name))
		if err != nil {
			fatal(err)
		}
		got, err1 := section(out)
		want, err2 := section(ref)
		switch {
		case err1 != nil || err2 != nil:
			failed++
			notes = append(notes, fmt.Sprintf("%s: %v %v", name, err1, err2))
		case bytes.Equal(got, want):
			same++
		default:
			differ++
			notes = append(notes, fmt.Sprintf("bytes differ from LASzip: %s (%d and %d bytes; first difference at %d)", name, len(got), len(want), firstDiff(got, want)))
		}
	}
	fmt.Printf("encode: %d identical to LASzip, %d differ, %d failed, %d without an uncompressed source\n", same, differ, failed, skipped)
	if verbose || len(notes) < 60 {
		for _, n := range notes {
			fmt.Println("  " + n)
		}
	}
}

func firstDiff(a, b []byte) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}
