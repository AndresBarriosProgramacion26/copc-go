module github.com/solomonsealed/copc-go/gridcog

go 1.26

require (
	github.com/solomonsealed/copc-go v0.0.0-00010101000000-000000000000
	github.com/solomonsealed/geotiff-go v0.0.0
	github.com/solomonsealed/zarr-go v0.0.0-20261031053404-f45e6850e792
)

require (
	github.com/klauspost/compress v1.20.3 // indirect
	github.com/solomonsealed/geozarr-go v0.0.0-20261026043112-2e9013828282 // indirect
	github.com/ulikunitz/xz v0.5.17 // indirect
)

// geotiff-go is not published yet, so this module builds beside a checkout of it, and the
// main module doesn't depend on it. Once it is, this package moves into grid.
replace (
	github.com/solomonsealed/copc-go => ../
	github.com/solomonsealed/geotiff-go => ../../geotiff-go
)
