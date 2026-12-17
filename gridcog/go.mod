module github.com/solomonsealed/copc-go/gridcog

go 1.26

require (
	github.com/solomonsealed/copc-go v0.0.0-20261217161613-25a9c016d7b6
	github.com/solomonsealed/geotiff-go v0.0.0-20261217075020-a903ad1ca035
	github.com/solomonsealed/zarr-go v0.2.1-0.20261217071903-c95a6b54bed1
)

require (
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/solomonsealed/geozarr-go v0.0.0-20261026043112-2e9013828282 // indirect
	github.com/ulikunitz/xz v0.5.18 // indirect
)

// geotiff-go has no tag yet, so this requires a commit of its main, and the main module
// doesn't depend on it. Here, this module builds against the copc-go beside it; where it
// is a dependency, Go ignores the replace and takes the copc-go required above.
replace github.com/solomonsealed/copc-go => ../
