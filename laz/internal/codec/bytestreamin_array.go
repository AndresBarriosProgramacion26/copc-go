// Copyright (c) 2007-2022 rapidlasso GmbH - fast tools to catch reality (Original C++ implementation)
// Copyright (c) 2026 Massimo Federico Bonfigli (Go port and modifications)
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// This file is a Go port of LASzip (https://github.com/LASzip/LASzip).
// Changes: translated from C++ to Go.
//
// Modified for copc-go: forked from golaz v0.2.2 (internal/laz), package
// renamed, streams made concrete and debug tracing removed. See NOTICE.

// bytestreamin_array.go — []byte-backed ByteStreamIn ported from
// src/bytestreamin_array.hpp. Used for layered v3/v4 decompression where
// each layer gets its own byte stream carved from a chunk.
package codec

import (
	"fmt"
	"io"
)

// ByteStreamInArray implements ByteStreamIn backed by an in-memory []byte slice.
type ByteStreamInArray struct {
	data []byte
	pos  int64 // current read position (C++: curr)
}

// NewByteStreamInArray creates a new ByteStreamInArray from a byte slice.
func NewByteStreamInArray(data []byte) *ByteStreamInArray {
	return &ByteStreamInArray{data: data}
}

// Init reinitializes the stream with new data, resetting position to 0.
func (s *ByteStreamInArray) Init(data []byte) {
	s.data = data
	s.pos = 0
}

// Remaining returns the bytes left to read.
func (s *ByteStreamInArray) Remaining() uint64 { return uint64(int64(len(s.data)) - s.pos) }

func (s *ByteStreamInArray) GetByte() (byte, error) {
	if s.pos >= int64(len(s.data)) {
		// Wraps io.EOF so over-reads classify as end-of-file, matching the
		// C++ ByteStreamInArray which throws EOF.
		return 0, fmt.Errorf("getByte: %w", io.EOF)
	}
	b := s.data[s.pos]
	s.pos++
	return b, nil
}

func (s *ByteStreamInArray) GetBytes(buf []byte) error {
	n := len(buf)
	if s.pos+int64(n) > int64(len(s.data)) {
		return fmt.Errorf("getBytes: at %d, need %d, have %d: %w", s.pos, n, len(s.data), io.ErrUnexpectedEOF)
	}
	copy(buf, s.data[s.pos:s.pos+int64(n)])
	s.pos += int64(n)
	return nil
}

func (s *ByteStreamInArray) Get16bitsLE(buf []byte) error {
	return s.GetBytes(buf[:2])
}

func (s *ByteStreamInArray) Get32bitsLE(buf []byte) error {
	return s.GetBytes(buf[:4])
}

func (s *ByteStreamInArray) Get64bitsLE(buf []byte) error {
	return s.GetBytes(buf[:8])
}

func (s *ByteStreamInArray) IsSeekable() bool {
	return true
}

func (s *ByteStreamInArray) Tell() (int64, error) {
	return s.pos, nil
}

func (s *ByteStreamInArray) SeekTo(position int64) error {
	if position < 0 || position > int64(len(s.data)) {
		return fmt.Errorf("seek: position %d out of range [0, %d]", position, len(s.data))
	}
	s.pos = position
	return nil
}

func (s *ByteStreamInArray) SeekEnd(distance int64) error {
	newPos := int64(len(s.data)) - distance
	if newPos < 0 || newPos > int64(len(s.data)) {
		return fmt.Errorf("seekEnd: distance %d out of range", distance)
	}
	s.pos = newPos
	return nil
}

func (s *ByteStreamInArray) SkipBytes(numBytes uint32) error {
	newPos := s.pos + int64(numBytes)
	if newPos > int64(len(s.data)) {
		return fmt.Errorf("skipBytes: cannot skip %d from %d (length %d)", numBytes, s.pos, len(s.data))
	}
	s.pos = newPos
	return nil
}
