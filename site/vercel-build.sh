#!/bin/sh
set -eu
SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
REPO_DIR="$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)"
WIRE_DIR="$REPO_DIR/wire"
export PATH="$PATH:/usr/local/go/bin"
case "$(go version 2>/dev/null || true)" in
  *"go1.26."* | *"go1.27."*) ;;
  *)
    case "$(uname -m)" in
      aarch64|arm64) arch=arm64 ;;
      *) arch=amd64 ;;
    esac
    rm -rf /tmp/go-toolchain
    mkdir -p /tmp/go-toolchain
    curl -fsSL "https://go.dev/dl/go1.26.0.linux-${arch}.tar.gz" | tar -C /tmp/go-toolchain -xz
    export PATH="/tmp/go-toolchain/go/bin:$PATH"
    ;;
esac
export GOTOOLCHAIN=auto
export GOPROXY=off
export GOWORK=off
cd "$WIRE_DIR"
exec go run -mod=readonly ./cmd/farisite build -site "$SCRIPT_DIR" -out "$SCRIPT_DIR/dist"
