# brotlidec

The decoder of [github.com/andybalholm/brotli](https://github.com/andybalholm/brotli) v1.3.0, MIT
License (`LICENSE`). The `.go` files are upstream's, unchanged. `block_length.go` is one table cut from
upstream's `brotli_bit_stream.go`, also unchanged. The encoder and `http.go` are left out.

## Why it is here

Upstream is one package, and its `http.go` imports `net/http`. Go then links the HTTP and TLS code
into every program that unpacks brotli. `vendorwake-exec` never uses the network, but it carried
about 1.6 MB of that code on every device. The setup page's `vendorwake.wasm.gz` carried about 0.5 MB.

## Updating

Copy the same files from the new upstream version, and change the version here and in `NOTICE`.
`TestBrotliDecMatchesUpstream` in `internal/feature/vendorwake/extract` fails when these files differ
from the version in `echod/go.mod`.
