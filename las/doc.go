// Package las reads and writes what is not compressed in a LAS file: the
// public header block, variable-length records, the layouts of point formats
// 0 to 10, extra-byte descriptors and coordinate reference system records. It
// holds points in columns (Points), the way the rest of copc-go passes them
// around.
//
// It covers LAS 1.0 to 1.4 and depends only on the standard library. Package
// laz decompresses point records into the same Points, and package copc reads
// them from any store.
package las
