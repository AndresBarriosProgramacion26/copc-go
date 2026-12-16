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

// bytestreamin.go — ByteStreamIn interface and bit-buffer logic ported from
// src/bytestreamin.hpp. The getBits() method replicates the exact bit-buffer
// algorithm of ByteStreamIn::getBits() for arithmetic decoding.
package codec

// ByteStreamIn is the input stream: chunks arrive as bytes, so there is only
// the array stream, and calls to it can inline.
type ByteStreamIn = *ByteStreamInArray
