// Package consistency holds the tests that check copc-go against laspy, lazrs,
// LASzip, PDAL and copc-validator. It has no code of its own; see README.md.
//
// The tests run in two ways. With COPC_PYTHON unset they replay what the reference
// tools said, recorded in testdata, in a few seconds. With COPC_PYTHON naming an
// interpreter, they drive the tools live through oracle.py.
package consistency
