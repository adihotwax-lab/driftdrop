#!/bin/sh
# Builds the Go program, and cloudflared for the internet link, for Android.
# Usage: ANDROID_NDK_HOME=... android/build-native.sh [abi...]
set -eu
cd "$(dirname "$0")/.."
root=$PWD
cloudflared_version=2026.9.3
bin="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/$(uname -s | tr 'A-Z' 'a-z')-x86_64/bin"
[ $# -gt 0 ] || set -- arm64-v8a armeabi-v7a x86_64

cf="$root/android/build/cloudflared"

export GOOS=android CGO_ENABLED=1
for abi; do
  unset GOARM
  case $abi in
    arm64-v8a) export GOARCH=arm64 CC="$bin/aarch64-linux-android26-clang" ;;
    armeabi-v7a) export GOARCH=arm GOARM=7 CC="$bin/armv7a-linux-androideabi26-clang" ;;
    x86_64) export GOARCH=amd64 CC="$bin/x86_64-linux-android26-clang" ;;
    *) echo "unknown ABI $abi" >&2; exit 1 ;;
  esac
  out="$root/android/app/src/main/jniLibs/$abi"
  mkdir -p "$out"
  # Newer phones use 16 KB memory pages.
  flags="-s -w -extldflags=-Wl,-z,max-page-size=16384"
  go build -trimpath -ldflags "$flags -X main.version=${VERSION_NAME:-dev}" -o "$out/libdriftdrop.so" .
  # cloudflared rarely changes and takes minutes to build, so keep it by version.
  kept="$root/android/build/cloudflared-$cloudflared_version/$abi"
  if [ ! -f "$kept" ]; then
    if [ ! -d "$cf" ]; then
      git clone -q --depth 1 --branch "$cloudflared_version" https://github.com/cloudflare/cloudflared "$cf"
    fi
    mkdir -p "$(dirname "$kept")"
    (cd "$cf" && go build -mod=mod -trimpath -ldflags "$flags -X main.Version=$cloudflared_version" -o "$kept" ./cmd/cloudflared)
  fi
  cp "$kept" "$out/libcloudflared.so"
done
