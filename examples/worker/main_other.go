//go:build !(js && wasm)

// Command worker runs only as WebAssembly in a Cloudflare Worker; see main.go.
package main

func main() { println("build with GOOS=js GOARCH=wasm: see build.sh") }
