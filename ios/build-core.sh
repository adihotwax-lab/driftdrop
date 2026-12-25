#!/bin/sh
# Builds the Go program as a library for iPhones and for the simulator.
# Usage: ios/build-core.sh [iphoneos] [iphonesimulator]
set -eu
cd "$(dirname "$0")/.."
[ $# -gt 0 ] || set -- iphoneos iphonesimulator
for sdk; do
  target=arm64-apple-ios16.0
  if [ "$sdk" = iphonesimulator ]; then target=$target-simulator; fi
  flags="-target $target -isysroot $(xcrun --sdk "$sdk" --show-sdk-path)"
  GOOS=ios GOARCH=arm64 CGO_ENABLED=1 CC="$(xcrun --sdk "$sdk" --find clang)" CGO_CFLAGS="$flags" CGO_LDFLAGS="$flags" \
    go build -trimpath -buildmode=c-archive -ldflags "-s -w -X main.version=${VERSION_NAME:-dev}" -o "ios/build/$sdk/libdriftdrop.a" .
done
