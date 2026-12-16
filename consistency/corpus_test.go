package consistency

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/las"
)

var corpusDir = flag.String("copc.corpus", "testdata/corpus", "the corpus directory")

// fileRead is what a reference tool read from a file.
type fileRead struct {
	Error     string            `json:"error"`
	Points    uint64            `json:"points"`
	Records   string            `json:"records"`
	Fields    map[string]string `json:"fields"`
	ExtraDims []string          `json:"extra_dims"`
}

type vlrAnswer struct {
	UserID      string `json:"user_id"`
	RecordID    uint16 `json:"record_id"`
	Description string `json:"description"`
	Size        uint64 `json:"size"`
	SHA         string `json:"sha"`
}

type laszipAnswer struct {
	Compressor      uint16   `json:"compressor"`
	Coder           uint16   `json:"coder"`
	Version         [3]int   `json:"version"`
	Options         uint32   `json:"options"`
	ChunkSize       uint32   `json:"chunk_size"`
	NumSpecialEVLRs int64    `json:"num_special_evlrs"`
	OffsetSpecial   int64    `json:"offset_special_evlrs"`
	Items           [][3]int `json:"items"`
}

// fileAnswer is what answers.json records about one file.
type fileAnswer struct {
	File           string        `json:"file"`
	Size           int64         `json:"size"`
	SHA            string        `json:"sha"`
	Signature      string        `json:"signature"`
	FileSourceID   uint16        `json:"file_source_id"`
	GlobalEncoding uint16        `json:"global_encoding"`
	GUID           string        `json:"guid"`
	Version        [2]uint8      `json:"version"`
	SystemID       string        `json:"system_id"`
	Software       string        `json:"software"`
	CreationDay    uint16        `json:"creation_day"`
	CreationYear   uint16        `json:"creation_year"`
	HeaderSize     uint16        `json:"header_size"`
	OffsetToPoints uint32        `json:"offset_to_points"`
	VLRCount       uint32        `json:"vlr_count"`
	FormatByte     uint8         `json:"point_format_byte"`
	RecordLength   uint16        `json:"record_length"`
	LegacyCount    uint32        `json:"legacy_count"`
	LegacyByReturn []uint32      `json:"legacy_by_return"`
	Scale          []string      `json:"scale"`
	Offset         []string      `json:"offset"`
	Max            []string      `json:"max"`
	Min            []string      `json:"min"`
	WaveformStart  uint64        `json:"waveform_start"`
	PointCount     uint64        `json:"point_count"`
	ByReturn       []uint64      `json:"by_return"`
	EVLRCount      uint32        `json:"evlr_count"`
	EVLRStart      uint64        `json:"evlr_start"`
	VLRs           []vlrAnswer   `json:"vlrs"`
	EVLRs          []vlrAnswer   `json:"evlrs"`
	VLRsError      string        `json:"vlrs_error"`
	LASzip         *laszipAnswer `json:"laszip"`
	LASzipRead     fileRead      `json:"laszip_read"`
	LazrsRead      fileRead      `json:"lazrs_read"`
}

// loadAnswers returns answers.json from a corpus.
func loadAnswers(t testing.TB, dir string) map[string]*fileAnswer {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "answers.json"))
	if err != nil {
		t.Fatalf("reading the corpus's answers: %v", err)
	}
	var answers map[string]*fileAnswer
	if err := json.Unmarshal(raw, &answers); err != nil {
		t.Fatalf("reading the corpus's answers: %v", err)
	}
	return answers
}

func sortedNames(m map[string]*fileAnswer) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])[:24]
}

// le returns a column's little-endian bytes.
func le[T ~int16 | ~uint16 | ~int32 | ~uint32 | ~uint64](col []T, size int) []byte {
	out := make([]byte, 0, len(col)*size)
	for _, v := range col {
		switch size {
		case 2:
			out = binary.LittleEndian.AppendUint16(out, uint16(v))
		case 4:
			out = binary.LittleEndian.AppendUint32(out, uint32(v))
		case 8:
			out = binary.LittleEndian.AppendUint64(out, uint64(v))
		}
	}
	return out
}

func floats32(col []float32) []byte {
	out := make([]byte, 0, len(col)*4)
	for _, v := range col {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(v))
	}
	return out
}

func floats64(col []float64) []byte {
	out := make([]byte, 0, len(col)*8)
	for _, v := range col {
		out = binary.LittleEndian.AppendUint64(out, math.Float64bits(v))
	}
	return out
}

func bitOf(flags []uint8, mask uint8) []byte {
	out := make([]byte, len(flags))
	for i, f := range flags {
		if f&mask != 0 {
			out[i] = 1
		}
	}
	return out
}

// fieldDigests returns the digests of a Points' columns under laspy's names, in the
// types laspy gives them.
func fieldDigests(p *las.Points, f las.Field) map[string]string {
	out := map[string]string{}
	add := func(name string, b []byte) { out[name] = digest(b) }
	ext := las.IsExtended(p.Format)
	if f&las.XYZ != 0 {
		add("X", le(p.X, 4))
		add("Y", le(p.Y, 4))
		add("Z", le(p.Z, 4))
	}
	if f&las.Intensity != 0 {
		add("intensity", le(p.Intensity, 2))
	}
	if f&las.Returns != 0 {
		add("return_number", p.ReturnNumber)
		add("number_of_returns", p.NumberOfReturns)
	}
	if f&las.Flags != 0 {
		add("scan_direction_flag", bitOf(p.Flags, las.FlagScanDirection))
		add("edge_of_flight_line", bitOf(p.Flags, las.FlagEdgeOfFlightLine))
		add("synthetic", bitOf(p.Flags, las.FlagSynthetic))
		add("key_point", bitOf(p.Flags, las.FlagKeyPoint))
		add("withheld", bitOf(p.Flags, las.FlagWithheld))
		if ext {
			add("overlap", bitOf(p.Flags, las.FlagOverlap))
		}
	}
	if f&las.Classification != 0 {
		add("classification", p.Classification)
	}
	if f&las.ScanAngle != 0 {
		if ext {
			add("scan_angle", le(p.ScanAngle, 2))
		} else {
			b := make([]byte, len(p.ScanAngle))
			for i, v := range p.ScanAngle {
				b[i] = byte(int8(v))
			}
			add("scan_angle_rank", b)
		}
	}
	if f&las.UserData != 0 {
		add("user_data", p.UserData)
	}
	if f&las.PointSourceID != 0 {
		add("point_source_id", le(p.PointSourceID, 2))
	}
	if f&las.GPSTime != 0 && las.HasGPSTime(p.Format) {
		add("gps_time", floats64(p.GPSTime))
	}
	if f&las.RGB != 0 && las.HasRGB(p.Format) {
		add("red", le(p.Red, 2))
		add("green", le(p.Green, 2))
		add("blue", le(p.Blue, 2))
	}
	if f&las.NIR != 0 && las.HasNIR(p.Format) {
		add("nir", le(p.NIR, 2))
	}
	if f&las.ScannerChannel != 0 && ext {
		add("scanner_channel", p.ScannerChannel)
	}
	if f&las.WavePacket != 0 && las.HasWavePacket(p.Format) {
		add("wavepacket_index", p.WavePacketIndex)
		add("wavepacket_offset", le(p.WaveOffset, 8))
		add("wavepacket_size", le(p.WaveSize, 4))
		add("return_point_wave_location", floats32(p.WaveLocation))
		add("x_t", floats32(p.WaveXT))
		add("y_t", floats32(p.WaveYT))
		add("z_t", floats32(p.WaveZT))
	}
	if f&las.ExtraBytes != 0 && p.ExtraSize > 0 {
		used := 0
		for _, d := range p.ExtraDims {
			add(d.Name, p.ExtraValues(d))
			used = d.Start + d.Size
		}
		if used < p.ExtraSize {
			// laspy's name for extra bytes nothing describes.
			add("ExtraBytes", p.ExtraValues(las.ExtraDim{Start: used, Size: p.ExtraSize - used}))
		}
	}
	return out
}

// floatsMatch compares floats with the repr Python recorded.
func floatsMatch(got []float64, want []string) error {
	for i, s := range want {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return err
		}
		if math.Float64bits(v) != math.Float64bits(got[i]) {
			return fmt.Errorf("[%d]: %v, want %v", i, got[i], v)
		}
	}
	return nil
}

// checkHeader compares a header with what Python read from its bytes.
func checkHeader(h *las.Header, a *fileAnswer) []string {
	var bad []string
	check := func(name string, got, want any) {
		if fmt.Sprint(got) != fmt.Sprint(want) {
			bad = append(bad, fmt.Sprintf("%s: %v, want %v", name, got, want))
		}
	}
	check("file source id", h.FileSourceID, a.FileSourceID)
	check("global encoding", h.GlobalEncoding, a.GlobalEncoding)
	check("guid", hex.EncodeToString(h.GUID[:]), a.GUID)
	check("version", [2]uint8{h.VersionMajor, h.VersionMinor}, a.Version)
	check("system id", h.SystemID, a.SystemID)
	check("software", h.Software, a.Software)
	check("creation day", h.CreationDay, a.CreationDay)
	check("creation year", h.CreationYear, a.CreationYear)
	check("header size", h.HeaderSize, a.HeaderSize)
	check("offset to points", h.OffsetToPoints, a.OffsetToPoints)
	check("vlr count", h.VLRCount, a.VLRCount)
	check("format", h.Format, a.FormatByte&0x3F)
	check("compressed", h.Compressed, a.FormatByte&0x80 != 0)
	check("record length", h.RecordLength, a.RecordLength)
	check("legacy count", h.LegacyPointCount, a.LegacyCount)
	check("legacy by return", h.LegacyPointsByReturn[:], a.LegacyByReturn)
	check("point count", h.PointCount, a.PointCount)
	check("by return", h.PointsByReturn[:len(a.ByReturn)], a.ByReturn)
	check("waveform start", h.WaveformStart, a.WaveformStart)
	check("evlr count", h.EVLRCount, a.EVLRCount)
	check("evlr start", h.EVLRStart, a.EVLRStart)
	for _, f := range []struct {
		name string
		got  [3]float64
		want []string
	}{{"scale", h.Scale, a.Scale}, {"offset", h.Offset, a.Offset}, {"min", h.Min, a.Min}, {"max", h.Max, a.Max}} {
		if err := floatsMatch(f.got[:], f.want); err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", f.name, err))
		}
	}
	return bad
}

func checkVLRs(what string, got []las.VLR, want []vlrAnswer) []string {
	var bad []string
	if len(got) != len(want) {
		return []string{fmt.Sprintf("%s: %d records, want %d", what, len(got), len(want))}
	}
	for i, w := range want {
		g := got[i]
		if g.UserID != w.UserID || g.RecordID != w.RecordID || g.Description != w.Description || uint64(len(g.Data)) != w.Size || digest(g.Data) != w.SHA {
			bad = append(bad, fmt.Sprintf("%s %d: %q %d %q %d bytes, want %+v", what, i, g.UserID, g.RecordID, g.Description, len(g.Data), w))
		}
	}
	return bad
}

// readCorpusFile reads a file the way a program would.
func readCorpusFile(ctx context.Context, store zarr.Store, name string, fields las.Field) (*copc.Reader, *las.Points, error) {
	r, err := copc.OpenLAZ(ctx, store, name, nil)
	if err != nil {
		return nil, nil, err
	}
	p, err := r.ReadAll(ctx, fields)
	if err != nil {
		return r, nil, err
	}
	return r, p, nil
}

// TestCorpus replays the recorded corpus through checkCorpus.
func TestCorpus(t *testing.T) { checkCorpus(t, *corpusDir) }

// checkCorpus reads every file of a corpus and compares it with what LASzip read,
// and lazrs where it read it too: the header, the records, and every field in raw
// integers. A file LASzip refuses, Go refuses.
func checkCorpus(t *testing.T, dir string) {
	answers := loadAnswers(t, dir)
	store := zarr.NewLocalStoreReadOnly(dir)
	ctx := context.Background()
	var identical, refused, comparisons, lazrsDisagree int
	for _, name := range sortedNames(answers) {
		a := answers[name]
		ref := a.LASzipRead
		if ref.Error == "" && a.LazrsRead.Error == "" && ref.Records != a.LazrsRead.Records {
			t.Errorf("%s: LASzip and lazrs read different points", name)
		}
		if (ref.Error == "") != (a.LazrsRead.Error == "") {
			lazrsDisagree++
		}
		r, p, err := readCorpusFile(ctx, store, name, las.All)
		if ref.Error != "" {
			if err == nil {
				t.Errorf("%s: LASzip refuses it (%s), and Go read %d points", name, ref.Error, p.Len())
				continue
			}
			refused++
			continue
		}
		if err != nil {
			t.Errorf("%s: LASzip read %d points, and Go refuses: %v", name, ref.Points, err)
			continue
		}
		if uint64(p.Len()) != ref.Points {
			t.Errorf("%s: read %d points, want %d", name, p.Len(), ref.Points)
			continue
		}
		for _, msg := range checkHeader(r.Header(), a) {
			t.Errorf("%s: header: %s", name, msg)
		}
		if a.VLRsError == "" {
			for _, msg := range checkVLRs("VLR", r.VLRs(), a.VLRs) {
				t.Errorf("%s: %s", name, msg)
			}
			if a.EVLRCount > 0 {
				evlrs, err := r.EVLRs(ctx)
				if err != nil {
					t.Errorf("%s: EVLRs: %v", name, err)
				}
				for _, msg := range checkVLRs("EVLR", evlrs, a.EVLRs) {
					t.Errorf("%s: %s", name, msg)
				}
			}
		}
		if a.LASzip != nil && r.LASzip() != nil {
			l, v := a.LASzip, r.LASzip()
			if l.Compressor != v.Compressor || l.ChunkSize != v.ChunkSize || l.Coder != v.Coder || len(l.Items) != len(v.Items) {
				t.Errorf("%s: LASzip record %+v, want %+v", name, v, l)
			}
		}
		got := fieldDigests(p, las.All)
		for field, want := range ref.Fields {
			comparisons++
			if got[field] != want {
				t.Errorf("%s: field %s differs from LASzip's", name, field)
			}
		}
		if len(got) != len(ref.Fields) {
			t.Errorf("%s: %d fields, laspy has %d", name, len(got), len(ref.Fields))
		}
		records, err := p.Pack(nil, 0, p.Len())
		if err != nil {
			t.Errorf("%s: packing the records: %v", name, err)
		} else if digest(records) != ref.Records {
			t.Errorf("%s: the records differ from LASzip's", name)
		} else {
			identical++
		}
	}
	report("corpus", fmt.Sprintf("%d files read identically to the references (%d fields compared), %d refused by both, %d where lazrs and LASzip disagree (LASzip decides)",
		identical, comparisons, refused, lazrsDisagree))
}

// TestSelectiveLayers decodes each layer alone, and requires its columns to match
// the full decode's while the others stay unallocated.
func TestSelectiveLayers(t *testing.T) { checkSelective(t, *corpusDir) }

func checkSelective(t *testing.T, dir string) {
	answers := loadAnswers(t, dir)
	store := zarr.NewLocalStoreReadOnly(dir)
	ctx := context.Background()
	fields := []las.Field{las.XYZ, las.Intensity, las.Returns, las.Flags, las.Classification, las.ScanAngle, las.UserData, las.PointSourceID, las.GPSTime, las.RGB, las.NIR, las.WavePacket, las.ScannerChannel, las.ExtraBytes}
	n := 0
	for _, name := range sortedNames(answers) {
		a := answers[name]
		if a.LASzipRead.Error != "" || a.PointCount == 0 || !strings.HasSuffix(name, ".laz") {
			continue
		}
		for _, f := range fields {
			_, p, err := readCorpusFile(ctx, store, name, f)
			if err != nil {
				t.Errorf("%s: field %#x: %v", name, f, err)
				continue
			}
			for field, d := range fieldDigests(p, f) {
				n++
				if want := a.LASzipRead.Fields[field]; d != want {
					t.Errorf("%s: %s decoded alone differs from LASzip's", name, field)
				}
			}
			if f&las.XYZ == 0 && p.X != nil {
				t.Errorf("%s: field %#x allocated X", name, f)
			}
		}
	}
	report("selective", fmt.Sprintf("%d columns decoded alone, identical to full decodes", n))
}

var (
	reportsMu sync.Mutex
	reports   []string
)

// report records a test's summary, printed at the end of the run.
func report(name, line string) {
	reportsMu.Lock()
	defer reportsMu.Unlock()
	reports = append(reports, name+": "+line)
}

func TestMain(m *testing.M) {
	flag.Parse()
	code := m.Run()
	slices.Sort(reports)
	for _, r := range reports {
		fmt.Println("consistency:", r)
	}
	closeOracle()
	os.Exit(code)
}

// TestCRSRecords reads the coordinate reference systems the corpus's files hold.
func TestCRSRecords(t *testing.T) {
	ctx := context.Background()
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	for _, name := range []string{"pf6_wkt.las", "pf6_wkt.laszip.laz", "pf1_wkt_v14.lazrs.laz"} {
		r, err := copc.OpenLAZ(ctx, store, name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(r.CRS(), `PROJCS["NAD83 / UTM zone 10N"`) {
			t.Errorf("%s: WKT %q", name, r.CRS())
		}
		if r.Header().GlobalEncoding&las.EncodingWKT == 0 {
			t.Errorf("%s: no WKT bit", name)
		}
	}
	for _, name := range []string{"pf1_geokeys.las", "pf1_geokeys.laszip.laz"} {
		r, err := copc.OpenLAZ(ctx, store, name, nil)
		if err != nil {
			t.Fatal(err)
		}
		g, err := r.GeoKeys()
		if err != nil {
			t.Fatal(err)
		}
		if g == nil || g.EPSG() != 26910 || len(g.Doubles) != 1 || !strings.HasPrefix(g.ASCII, "NAD83") {
			t.Errorf("%s: keys %+v", name, g)
		}
	}
}
