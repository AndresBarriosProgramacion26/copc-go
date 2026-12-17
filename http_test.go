package copc_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	zarr "github.com/solomonsealed/zarr-go"
	"github.com/solomonsealed/zarr-go/httpstore"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/las"
	"github.com/solomonsealed/copc-go/laz"
)

// rangeServer serves files as web servers and S3 do: a range that runs past the end
// of a file comes back shortened, in a 206, and one that starts past it gets a 416.
// It counts the responses by status.
type rangeServer struct {
	*httptest.Server
	mu     sync.Mutex
	status map[int]int
}

func newRangeServer(t *testing.T, files map[string][]byte) *rangeServer {
	s := &rangeServer{status: map[int]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Path-style S3 puts the bucket first.
		name := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/bucket"), "/")
		data, ok := files[name]
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		if !ok {
			http.NotFound(rec, r)
		} else {
			http.ServeContent(rec, r, name, time.Time{}, bytes.NewReader(data))
		}
		s.mu.Lock()
		s.status[rec.status]++
		s.mu.Unlock()
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *rangeServer) responses() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprint(s.status)
}

func (s *rangeServer) requests() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.status {
		n += c
	}
	return int64(n)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// Reading to the end of a file asks for more than there is, and leaves it to the
// store to say where the file ends: the EVLRs, a chunk table after the last chunk,
// the points of unchunked LAZ or of chunks without a table, and a file shorter than
// the first read. Over HTTP and S3, from a server that shortens ranges as real ones
// do, every one of them reads what a store in memory does, in as many requests: the
// store says how long the file is. With zarr-go v0.1.0 and v0.2.0 every one failed:
// httpstore refused the shortened range, and the read of the byte past it got a 416
// (#6).
func TestReadToTheEndOverHTTP(t *testing.T) {
	ctx := context.Background()
	evlr := las.VLR{UserID: "e", RecordID: 1, Description: "an EVLR", Data: bytes.Repeat([]byte("evlr"), 1000)}
	withTable, _ := lazFile(t, 7, 100, []int{500}, nil)
	withEVLRs, _ := lazFile(t, 7, 100, []int{500}, []las.VLR{evlr})
	unchunked, err := os.ReadFile("consistency/testdata/corpus/las12_pf3_1000pts_with_extrabytes_v1pw.laz")
	if err != nil {
		t.Fatal(err)
	}
	// A compressor that stops before its chunk table leaves the pointer to it at the
	// first chunk: LASzip then reads the chunks in turn, to the end of the file.
	noTable := bytes.Clone(withTable)
	start := binary.LittleEndian.Uint32(noTable[96:])
	binary.LittleEndian.PutUint64(noTable[start:], uint64(start))
	short := &las.MemoryOutput{}
	w, err := las.NewWriter(short, header(0), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WritePoints(las.NewPoints(0, 0, las.All, 5)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	copcFile, _ := writeNodes(t, map[copc.Key]int{{Level: 1, X: 1, Y: 1, Z: 1}: 50, {Level: 2, X: 3, Y: 0, Z: 2}: 20}, 4096)
	files := map[string][]byte{
		"table.laz":     withTable,
		"evlrs.laz":     withEVLRs,
		"unchunked.laz": unchunked,
		"notable.laz":   noTable,
		"short.las":     short.Data,
		"f.copc.laz":    copcFile,
	}
	srv := newRangeServer(t, files)
	mem := zarr.NewMemoryStore()
	for name, data := range files {
		if err := mem.Set(ctx, name, data); err != nil {
			t.Fatal(err)
		}
	}
	web, err := httpstore.New(srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	s3 := httpstore.NewS3(httpstore.S3Config{Bucket: "bucket", Endpoint: srv.URL, Anonymous: true}, nil)

	// What a file gives, read to the end in each way.
	read := func(st zarr.Store, name string) (string, error) {
		r, err := copc.OpenLAZ(ctx, st, name, nil)
		if err != nil {
			return "", err
		}
		evlrs, err := r.EVLRs(ctx)
		if err != nil {
			return "", fmt.Errorf("EVLRs: %w", err)
		}
		table, err := r.ChunkTable(ctx)
		if err != nil {
			return "", fmt.Errorf("ChunkTable: %w", err)
		}
		p, err := r.ReadAll(ctx, las.All)
		if err != nil {
			return "", fmt.Errorf("ReadAll: %w", err)
		}
		records, err := p.Pack(nil, 0, p.Len())
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%v %d %x", evlrs, len(table), records), nil
	}
	for _, tc := range []struct {
		name  string
		check func(r *copc.Reader)
	}{
		{"table.laz", func(r *copc.Reader) {
			if r.Header().EVLRCount != 0 {
				t.Error("table.laz has EVLRs, so its table doesn't end the file")
			}
		}},
		{"evlrs.laz", nil},
		{"unchunked.laz", func(r *copc.Reader) {
			if r.LASzip().Compressor != laz.CompressorPointwise {
				t.Errorf("unchunked.laz has compressor %d", r.LASzip().Compressor)
			}
		}},
		{"notable.laz", func(r *copc.Reader) {
			if table, err := r.ChunkTable(ctx); err != nil || table != nil {
				t.Errorf("notable.laz has a chunk table: %v, %v", table, err)
			}
		}},
		{"short.las", nil},
	} {
		counted := &countStore{Store: mem}
		want, err := read(counted, tc.name)
		if err != nil {
			t.Fatalf("%s from memory: %v", tc.name, err)
		}
		if r, err := copc.OpenLAZ(ctx, mem, tc.name, nil); err == nil && tc.check != nil {
			tc.check(r)
		}
		for _, st := range []struct {
			name  string
			store zarr.Store
		}{{"HTTP", web}, {"S3", s3}} {
			before := srv.requests()
			got, err := read(st.store, tc.name)
			if err != nil {
				t.Errorf("%s over %s: %v", tc.name, st.name, err)
			} else if got != want {
				t.Errorf("%s over %s reads differently from memory", tc.name, st.name)
			} else if n := srv.requests() - before; n != counted.requests.Load() {
				t.Errorf("%s over %s: %d requests, and %d from memory", tc.name, st.name, n, counted.requests.Load())
			}
		}
	}

	// COPC: validating reads the EVLRs, and queries read exact ranges.
	for _, st := range []struct {
		name  string
		store zarr.Store
	}{{"memory", mem}, {"HTTP", web}, {"S3", s3}} {
		f, err := copc.Open(ctx, st.store, "f.copc.laz", nil)
		if err != nil {
			t.Fatalf("over %s: %v", st.name, err)
		}
		if rep, err := f.Validate(ctx, true); err != nil {
			t.Errorf("validating over %s: %v", st.name, err)
		} else if len(rep.Errors) > 0 {
			t.Errorf("validating over %s: %v", st.name, rep.Errors)
		}
		if p, err := f.Query(ctx, copc.Query{}); err != nil || p.Len() != 70 {
			t.Errorf("a query over %s: %v, %v", st.name, p, err)
		}
	}
	t.Logf("responses by status: %s", srv.responses())
}
