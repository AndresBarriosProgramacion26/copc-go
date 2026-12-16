package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	zarr "github.com/solomonsealed/zarr-go"

	copc "github.com/solomonsealed/copc-go"
	"github.com/solomonsealed/copc-go/las"
)

// fileTransport serves one file at any URL, and records each request: its URL, its
// range, and how much of the body was read.
type fileTransport struct {
	data         []byte
	ignoreRanges bool
	status       int   // if not 0, every response's
	err          error // if not nil, every request's

	mu   sync.Mutex
	reqs []*served
}

type served struct {
	url, rng string
	read     int64
}

type countingBody struct {
	r io.Reader
	s *served
	m *sync.Mutex
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.m.Lock()
	b.s.read += int64(n)
	b.m.Unlock()
	return n, err
}

func (b *countingBody) Close() error { return nil }

func (t *fileTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s := &served{url: req.URL.String(), rng: req.Header.Get("Range")}
	t.mu.Lock()
	t.reqs = append(t.reqs, s)
	t.mu.Unlock()
	if t.err != nil {
		return nil, t.err
	}
	rec := httptest.NewRecorder()
	if t.status != 0 {
		rec.WriteHeader(t.status)
	} else {
		r := req.Clone(req.Context())
		if t.ignoreRanges {
			r.Header.Del("Range")
		}
		http.ServeContent(rec, r, "", time.Time{}, bytes.NewReader(t.data))
	}
	resp := rec.Result()
	resp.Body = &countingBody{r: resp.Body, s: s, m: &t.mu}
	return resp, nil
}

func withTransport(t *testing.T, tr *fileTransport) {
	t.Helper()
	old := httpClient
	httpClient = &http.Client{Transport: tr}
	t.Cleanup(func() { httpClient = old })
}

// A URL's path and query go to the server as they are, on every request: a version
// or a signature in the query must not move, and nor must the path's escapes.
func TestURLsKeptWhole(t *testing.T) {
	data, err := os.ReadFile(corpusFile("terrain_pf6.copc.laz"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"https://example.com/cloud/tile.copc.laz",
		"https://example.com/cloud/tile.copc.laz?versionId=123",
		"https://example.com/cloud/a%20b%2Bc%2Fd%7E.copc.laz?X-Amz-Signature=secret%2F1&versionId=7",
	} {
		tr := &fileTransport{data: data}
		withTransport(t, tr)
		st, key, err := openStore(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := copc.Open(t.Context(), st, key, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := f.Query(t.Context(), copc.Query{Resolution: 10, Fields: las.XYZ}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if len(tr.reqs) < 3 {
			t.Errorf("%s: %d requests", name, len(tr.reqs))
		}
		for _, s := range tr.reqs {
			if s.url != name {
				t.Errorf("asked for %s, not %s", s.url, name)
			}
		}
	}
}

// A server that ignores ranges sends the whole file, and only what was asked for
// is read of it.
func TestIgnoredRanges(t *testing.T) {
	data, err := os.ReadFile(corpusFile("terrain_pf6.copc.laz"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	u, _ := url.Parse("https://example.com/f.copc.laz")
	for _, ignore := range []bool{false, true} {
		tr := &fileTransport{data: data, ignoreRanges: ignore}
		st := newURLStore(u, &http.Client{Transport: tr})
		f, err := copc.Open(ctx, st, st.key, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Query(ctx, copc.Query{Resolution: 10}); err != nil {
			t.Error(err)
		}
		for _, s := range tr.reqs {
			var from, to int64
			if _, err := fmt.Sscanf(s.rng, "bytes=%d-%d", &from, &to); err != nil {
				t.Errorf("range %q", s.rng)
			} else if s.read > to+1 {
				t.Errorf("ignoring ranges %v: read %d bytes of the body for %s", ignore, s.read, s.rng)
			}
		}
		// The way a store says a range goes past the end, and what is left of one
		// that starts inside.
		size := int64(len(data))
		got, ok, err := st.Get(ctx, st.key, zarr.ByteRange{Offset: size + 10, Length: 5})
		if !ok || err == nil {
			t.Errorf("ignoring ranges %v: past the end: %d bytes, %v, %v", ignore, len(got), ok, err)
		}
		got, ok, err = st.Get(ctx, st.key, zarr.ByteRange{Offset: size - 3, Length: 10})
		if !ok || err != nil || !bytes.Equal(got, data[size-3:]) {
			t.Errorf("ignoring ranges %v: across the end: %d bytes, %v, %v", ignore, len(got), ok, err)
		}
		got, ok, err = st.Get(ctx, st.key, zarr.ByteRange{Offset: -8})
		if !ok || err != nil || !bytes.Equal(got, data[size-8:]) {
			t.Errorf("ignoring ranges %v: suffix: %d bytes, %v, %v", ignore, len(got), ok, err)
		}
		if _, ok, err := st.Get(ctx, "other", zarr.ByteRange{}); ok || err != nil {
			t.Errorf("another key: %v, %v", ok, err)
		}
	}
}

// Errors name the URL without its query's values, which can be secrets.
func TestURLErrorsRedacted(t *testing.T) {
	name := "https://user:pw@example.com/f.copc.laz?X-Amz-Signature=secret&versionId=7"
	for _, tr := range []*fileTransport{{status: http.StatusForbidden}, {err: errors.New("connection refused")}} {
		withTransport(t, tr)
		st, key, err := openStore(name)
		if err != nil {
			t.Fatal(err)
		}
		_, err = copc.OpenLAZ(context.Background(), st, key, nil)
		if err == nil {
			t.Fatal("no error")
		}
		msg := err.Error()
		if strings.Contains(msg, "secret") || strings.Contains(msg, "pw") || !strings.Contains(msg, "example.com/f.copc.laz?X-Amz-Signature=…&versionId=…") {
			t.Errorf("error %q", msg)
		}
	}
	if _, ok, err := newURLStore(&url.URL{Scheme: "https", Host: "example.com", Path: "/gone"}, &http.Client{Transport: &fileTransport{status: http.StatusNotFound}}).Get(context.Background(), "gone", zarr.ByteRange{Length: 1}); ok || err != nil {
		t.Errorf("404: %v, %v", ok, err)
	}
}
