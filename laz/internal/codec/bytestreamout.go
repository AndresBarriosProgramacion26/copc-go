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

// bytestreamout.go — ByteStreamOut interface ported from
// src/bytestreamout.hpp. This is the output mirror of ByteStreamIn.
// The C++ base class also carries a putBits/flushBits bit buffer, but the
// LASzip writer core never uses it, so it is intentionally not ported.
package codec

// ByteStreamOut is the output stream: chunks are built in memory, so there is
// only the array stream.
type ByteStreamOut = *ByteStreamOutArray
