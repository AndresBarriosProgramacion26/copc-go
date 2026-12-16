// Package laz reads and writes LAZ point data a chunk at a time: the LASzip
// record, the chunk table, and a decoder and an encoder that work on the bytes
// of one chunk, which is what COPC needs and file-level codecs don't offer.
// Decoding can skip the layers of formats 6 to 10 that a caller did not ask for.
//
// The package does no I/O when reading, and takes any store's bytes: package copc
// finds them. Writer writes whole files front to back.
//
// The codec underneath is a fork of golaz, a port of LASzip, and writes what
// LASzip writes byte for byte; see the consistency directory.
package laz
