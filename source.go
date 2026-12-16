package copc

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	zarr "github.com/solomonsealed/zarr-go"
)

// source reads ranges of one value of a store, and checks what comes back: a
// server may send less than asked for.
type source struct {
	store zarr.Store
	key   string
}

// Get returns exactly n bytes at offset.
func (s source) get(ctx context.Context, offset, n int64) ([]byte, error) {
	if offset < 0 || n < 0 {
		return nil, fmt.Errorf("copc: %s: %d bytes at offset %d", s.key, n, offset)
	}
	if n == 0 {
		return nil, nil
	}
	data, ok, err := s.store.Get(ctx, s.key, zarr.ByteRange{Offset: offset, Length: n})
	if err != nil {
		return nil, fmt.Errorf("copc: %s: %w", s.key, err)
	}
	if !ok {
		return nil, fmt.Errorf("copc: %s: not found", s.key)
	}
	if int64(len(data)) != n {
		return nil, fmt.Errorf("copc: %s: got %d bytes of %d at offset %d: the file is cut short", s.key, len(data), n, offset)
	}
	return data, nil
}

// prefix returns up to n bytes from the start: all of the value if it is shorter.
// Stores refuse a range past the end of a value, and say that the value exists, so
// that is the one case that reads the whole value.
func (s source) prefix(ctx context.Context, n int64) ([]byte, error) {
	data, ok, err := s.store.Get(ctx, s.key, zarr.ByteRange{Offset: 0, Length: n})
	if err == nil && !ok {
		return nil, fmt.Errorf("copc: %s: not found", s.key)
	}
	if err != nil {
		if !ok {
			return nil, fmt.Errorf("copc: %s: %w", s.key, err)
		}
		data, ok, err = s.store.Get(ctx, s.key, zarr.ByteRange{})
		if err != nil {
			return nil, fmt.Errorf("copc: %s: %w", s.key, err)
		}
		if !ok {
			return nil, fmt.Errorf("copc: %s: not found", s.key)
		}
	}
	return data[:min(int64(len(data)), n)], nil
}

// from returns everything from offset to the end of the value, refusing more than limit
// bytes without fetching them: a file decides the offset. Stores refuse a range past the
// end of a value and say that the value exists, and then the rest is short enough to ask
// for; others just send what there is.
func (s source) from(ctx context.Context, offset, limit int64) ([]byte, error) {
	data, ok, err := s.store.Get(ctx, s.key, zarr.ByteRange{Offset: offset, Length: limit + 1})
	if err != nil && ok {
		data, ok, err = s.store.Get(ctx, s.key, zarr.ByteRange{Offset: offset})
	}
	if err != nil {
		return nil, fmt.Errorf("copc: %s: %w", s.key, err)
	}
	if !ok {
		return nil, fmt.Errorf("copc: %s: not found", s.key)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("copc: %s: more than %d bytes from offset %d, the limit", s.key, limit, offset)
	}
	return data, nil
}

// suffix returns the last n bytes.
func (s source) suffix(ctx context.Context, n int64) ([]byte, error) {
	data, ok, err := s.store.Get(ctx, s.key, zarr.ByteRange{Offset: -n})
	if err != nil {
		return nil, fmt.Errorf("copc: %s: %w", s.key, err)
	}
	if !ok {
		return nil, fmt.Errorf("copc: %s: not found", s.key)
	}
	if int64(len(data)) != n {
		return nil, fmt.Errorf("copc: %s: got %d of the last %d bytes", s.key, len(data), n)
	}
	return data, nil
}

// span is a range of a file holding one chunk.
type span struct {
	offset, size int64
	// index is what the caller needs to find its chunk again.
	index int
}

// request is one read that covers several spans.
type request struct {
	offset, size int64
	spans        []span
}

// mergeSpans groups spans into requests: spans closer than gap share a request,
// up to maxBytes of it, as zarr-go does for the inner chunks of a shard.
func mergeSpans(spans []span, gap, maxBytes int64) []request {
	slices.SortFunc(spans, func(a, b span) int {
		switch {
		case a.offset < b.offset:
			return -1
		case a.offset > b.offset:
			return 1
		}
		return 0
	})
	var out []request
	for _, s := range spans {
		if n := len(out); n > 0 {
			last := &out[n-1]
			end := last.offset + last.size
			if gap >= 0 && s.offset-end <= gap && s.offset >= end && s.offset+s.size-last.offset <= maxBytes {
				last.size = s.offset + s.size - last.offset
				last.spans = append(last.spans, s)
				continue
			}
		}
		out = append(out, request{offset: s.offset, size: s.size, spans: []span{s}})
	}
	return out
}

// readSpans fetches spans and calls fn for each with its bytes. Nearby spans share
// a request; the chunks of a request still decode on separate goroutines, or merging
// would make a file decode one request at a time. Each goroutine has its own state,
// such as a decoder. Once a call fails or ctx ends, no new ones start.
func readSpans[S any](ctx context.Context, src source, spans []span, o *Options, newState func() (S, error), fn func(state S, s span, data []byte) error) error {
	type fetch struct {
		request
		once sync.Once
		data []byte
		err  error
		left atomic.Int64
	}
	requests := mergeSpans(spans, o.MergeGap, o.MaxRequestBytes)
	fetches := make([]fetch, len(requests))
	type job struct {
		f *fetch
		s span
	}
	jobs := make([]job, 0, len(spans))
	for i := range requests {
		f := &fetches[i]
		f.request = requests[i]
		f.left.Store(int64(len(f.spans)))
		for _, s := range f.spans {
			jobs = append(jobs, job{f, s})
		}
	}
	return parallel(ctx, len(jobs), o.Concurrency, newState, func(ctx context.Context, st S, i int) error {
		j := jobs[i]
		f := j.f
		f.once.Do(func() { f.data, f.err = src.get(ctx, f.offset, f.size) })
		if f.err != nil {
			return f.err
		}
		from := j.s.offset - f.offset
		err := fn(st, j.s, f.data[from:from+j.s.size])
		if f.left.Add(-1) == 0 {
			f.data = nil // a large read does not keep every request in memory
		}
		return err
	})
}

// parallel runs fn(i) for i in [0, n) on at most workers goroutines, each with
// its own state from newState, and returns the first error. Once a call fails or
// ctx ends, no new ones start.
func parallel[S any](ctx context.Context, n, workers int, newState func() (S, error), fn func(ctx context.Context, state S, i int) error) error {
	workers = min(workers, n)
	if workers <= 1 {
		if n == 0 {
			return nil
		}
		st, err := newState()
		if err != nil {
			return err
		}
		for i := range n {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := fn(ctx, st, i); err != nil {
				return err
			}
		}
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		next     atomic.Int64
		firstErr error
		once     sync.Once
		wg       sync.WaitGroup
	)
	fail := func(err error) {
		once.Do(func() {
			firstErr = err
			cancel()
		})
	}
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := newState()
			if err != nil {
				fail(err)
				return
			}
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				if err := fn(ctx, st, i); err != nil {
					fail(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}
