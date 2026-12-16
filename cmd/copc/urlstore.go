package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	zarr "github.com/solomonsealed/zarr-go"
)

// httpClient makes the requests of http(s) files.
var httpClient = http.DefaultClient

// urlStore reads one file over HTTP, at exactly the URL it was given: its path
// escaped as it was, and its query, which may name a version or hold a signature.
// Its key is the file's name. Errors leave out the query's values.
type urlStore struct {
	url    string
	key    string
	client *http.Client
}

func newURLStore(u *url.URL, client *http.Client) *urlStore {
	whole := *u
	whole.Fragment, whole.RawFragment = "", ""
	return &urlStore{url: whole.String(), key: path.Base(u.Path), client: client}
}

func (s *urlStore) Get(ctx context.Context, key string, r zarr.ByteRange) ([]byte, bool, error) {
	if key != s.key {
		return nil, false, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, false, s.redact(err)
	}
	switch {
	case r.IsFull():
	case r.Offset < 0:
		req.Header.Set("Range", fmt.Sprintf("bytes=%d", r.Offset))
	case r.Length == 0:
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", r.Offset))
	default:
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", r.Offset, r.Offset+r.Length-1))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, false, s.redact(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusGone:
		return nil, false, nil
	case http.StatusRequestedRangeNotSatisfiable:
		return nil, true, s.pastEnd(r)
	case http.StatusPartialContent:
		data, err := readUpTo(resp.Body, most(r))
		if err != nil {
			return nil, true, s.redact(err)
		}
		return data, true, nil
	case http.StatusOK:
		if r.IsFull() {
			data, err := io.ReadAll(resp.Body)
			if err != nil {
				return nil, true, s.redact(err)
			}
			return data, true, nil
		}
		// The server ignored the range: the body is the whole file. Reading stops
		// at the range's end, and the range is cut out as a server would have. A
		// suffix needs all of it.
		end := int64(-1)
		if r.Offset >= 0 && r.Length > 0 {
			end = r.Offset + r.Length
		}
		data, err := readUpTo(resp.Body, end)
		if err != nil {
			return nil, true, s.redact(err)
		}
		size := int64(len(data))
		switch {
		case r.Offset < 0:
			return data[max(0, size+r.Offset):], true, nil
		case r.Offset >= size:
			return nil, true, s.pastEnd(r)
		case end < 0:
			return data[r.Offset:], true, nil
		}
		return data[r.Offset:min(size, end)], true, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return nil, false, fmt.Errorf("%s: HTTP %d %s", s.redacted(), resp.StatusCode, bytes.TrimSpace(body))
}

// pastEnd is the error for a range that starts past the end of the file, which
// says the file exists: it is shorter.
func (s *urlStore) pastEnd(r zarr.ByteRange) error {
	return fmt.Errorf("%s: %v is past the end", s.redacted(), r)
}

// most returns the most bytes a range holds, or -1 if it goes to the end.
func most(r zarr.ByteRange) int64 {
	switch {
	case r.Offset < 0:
		return -r.Offset
	case r.Length > 0:
		return r.Length
	}
	return -1
}

// readUpTo reads at most n bytes, or everything if n is negative.
func readUpTo(body io.Reader, n int64) ([]byte, error) {
	if n >= 0 {
		body = io.LimitReader(body, n)
	}
	return io.ReadAll(body)
}

// redacted returns the URL with the values of its query left out.
func (s *urlStore) redacted() string {
	u, err := url.Parse(s.url)
	if err != nil {
		return s.key
	}
	if u.RawQuery != "" {
		var keys []string
		for _, kv := range strings.Split(u.RawQuery, "&") {
			k, _, _ := strings.Cut(kv, "=")
			keys = append(keys, k+"=…")
		}
		u.RawQuery = strings.Join(keys, "&")
	}
	u.User = nil
	return u.String()
}

// redact takes the URL out of an error from the client, which quotes it whole.
func (s *urlStore) redact(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("%s %s: %w", ue.Op, s.redacted(), ue.Err)
	}
	return fmt.Errorf("%s: %w", s.redacted(), err)
}
