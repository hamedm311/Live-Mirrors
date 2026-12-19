#!/usr/bin/env bash
# Build a LiveMirror release package:
#   scripts/package.sh VERSION [ARCH...]      (ARCH: amd64 arm64; default: both)
# Output in dist/: livemirror_<VERSION>_linux_<ARCH>.tar.gz and SHA256SUMS.
# Each package holds everything install.sh / update.sh need, so a server
# never needs Go or the Go module proxy.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

VERSION="${1:?usage: scripts/package.sh VERSION [ARCH...]}"
shift
[[ $# -gt 0 ]] || set -- amd64 arm64
ARCHES=("$@")
[[ $VERSION =~ ^[A-Za-z0-9._+-]+$ ]] || { echo "bad version: $VERSION" >&2; exit 2; }
GO="${GO:-$(command -v go || echo /usr/local/go/bin/go)}"

rm -rf dist && mkdir -p dist
for arch in "${ARCHES[@]}"; do
    name="livemirror_${VERSION}_linux_${arch}"
    stage="dist/$name"
    mkdir -p "$stage/bin"
    echo "==> $name"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" "$GO" build -trimpath \
        -ldflags "-s -w -X main.version=$VERSION" -o "$stage/bin/livemirror" ./cmd/livemirror
    cp -a deploy docs README.md install.sh update.sh "$stage/"
    printf '%s\n' "$VERSION" > "$stage/VERSION"
    tar -C dist --owner=0 --group=0 -czf "dist/$name.tar.gz" "$name"
    rm -rf "$stage"
done
(cd dist && sha256sum ./*.tar.gz | sed 's# \./# #' > SHA256SUMS)
cat dist/SHA256SUMS
