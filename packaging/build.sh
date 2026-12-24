#!/usr/bin/env bash
# Builds the desktop app for the system it runs on, or for Windows and Linux
# from any system. Usage: packaging/build.sh windows|linux|macos VERSION
set -euo pipefail
cd "$(dirname "$0")/.."
target=$1 version=$2
mkdir -p dist
flags="-s -w -X main.version=$version"

case $target in
windows)
  number=${version#v}
  [[ $number =~ ^[0-9]+(\.[0-9]+)*$ ]] || number=0.0.0
  go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64,arm64 --icon packaging/icon.png \
    --manifest gui --product-name Driftdrop --file-description Driftdrop \
    --product-version "$number" --file-version "$number"
  trap 'rm -f rsrc_windows_*.syso' EXIT
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -tags desktop -trimpath \
      -ldflags "$flags -H windowsgui" -o "dist/driftdrop-windows-$arch.exe" .
  done
  ;;
linux)
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -tags desktop -trimpath \
      -ldflags "$flags" -o "dist/driftdrop-linux-$arch" .
  done
  ;;
macos)
  app=dist/Driftdrop.app
  rm -rf "$app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" dist/icon.iconset
  for arch in amd64 arm64; do
    CGO_ENABLED=1 GOOS=darwin GOARCH=$arch go build -tags desktop -trimpath -ldflags "$flags" -o "dist/$arch" .
  done
  lipo -create -output "$app/Contents/MacOS/Driftdrop" dist/amd64 dist/arm64
  for size in 16 32 128 256 512; do
    sips -z $size $size packaging/icon.png --out "dist/icon.iconset/icon_${size}x$size.png" > /dev/null
  done
  iconutil -c icns dist/icon.iconset -o "$app/Contents/Resources/icon.icns"
  sed "s/VERSION/${version#v}/" packaging/Info.plist > "$app/Contents/Info.plist"
  codesign --force --deep --sign - "$app"
  (cd dist && ditto -c -k --keepParent Driftdrop.app driftdrop-macos.zip)
  rm -rf dist/amd64 dist/arm64 dist/icon.iconset "$app"
  ;;
esac
