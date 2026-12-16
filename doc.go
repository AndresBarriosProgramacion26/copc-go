// Package copc reads and writes point clouds in COPC, LAZ and LAS files, in pure
// Go, from any zarr-go store: local files, HTTP, S3 and R2.
//
// Open reads a COPC file: Query takes bounds and a resolution, fetches only the
// hierarchy pages and node chunks it needs, decodes only the layers of the fields
// asked for, and returns columnar las.Points. OpenLAZ reads plain LAS and LAZ
// files a chunk at a time. Package build writes COPC files from inputs larger than
// memory, and Writer writes the file itself.
//
// Everything is checked against laspy, lazrs, LASzip, PDAL and copc-validator:
// see the consistency directory.
package copc
