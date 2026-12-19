#!/bin/sh
# Builds with native libheif. Needs: Go, a C compiler, libheif-dev.
# Linuxbrew's pkg-config ignores system paths, so point it at them explicitly.
# For a build without HEIC (no libheif needed):  go build -tags noheic ./cmd/photocurator
set -e
export PKG_CONFIG_PATH="/usr/lib/x86_64-linux-gnu/pkgconfig:/usr/share/pkgconfig:${PKG_CONFIG_PATH}"
VERSION="${VERSION:-dev}"
go build -ldflags "-X main.version=${VERSION}" -o photocurator ./cmd/photocurator
