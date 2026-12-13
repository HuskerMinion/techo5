#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
NDK="${NDK:-$HOME/Android/Sdk/ndk/28.2.13676358}"
TOOLCHAIN="$NDK/toolchains/llvm/prebuilt/linux-x86_64/bin"
CC="$TOOLCHAIN/armv7a-linux-androideabi21-clang"
STRIP="$TOOLCHAIN/llvm-strip"

if [[ ! -x "$CC" ]]; then
    echo "error: NDK clang not found at $CC (set NDK=/path/to/ndk)" >&2
    exit 1
fi
if [[ ! -x "$STRIP" ]]; then
    echo "error: NDK llvm-strip not found at $STRIP" >&2
    exit 1
fi
if ! command -v go >/dev/null 2>&1; then
    echo "error: go not found in PATH" >&2
    exit 1
fi

OUT_DIR="$SCRIPT_DIR/out"
OUT="$OUT_DIR/pryon_stream"
EXEC_OUT="$OUT_DIR/vendorwake-exec"
mkdir -p "$OUT_DIR"

"$CC" -Wall -Wextra -O2 -fPIE -pie -o "$OUT" "$SCRIPT_DIR/pryon_stream.c" -ldl
"$STRIP" --strip-all "$OUT"

(
    cd "$REPO_ROOT/echod"
    CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 \
        go build -trimpath -ldflags "-s -w" -o "$EXEC_OUT" ./cmd/vendorwake-exec
)

ls -lh "$OUT" "$EXEC_OUT"
