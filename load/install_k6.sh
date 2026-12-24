#!/usr/bin/env bash
# Fetch a pinned k6 into data/raw/, which is gitignored.
#
# k6 is a test tool, not a dependency of the engine, so it is not vendored and
# not required to build or run anything else. The version and checksum are
# pinned because an unpinned load-test tool silently changes what the numbers
# in docs/BENCHMARKS.md mean.
set -euo pipefail

VERSION="2.4.0"
SHA256="5a5ecf23529ccf93135bc7e5b0c1cd5126ecf5f2672e22eed1556a0ab74abb87"
PLATFORM="linux-amd64"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEST="$ROOT/data/raw/k6"
BIN="$DEST/k6-v$VERSION-$PLATFORM/k6"

if [ -x "$BIN" ]; then
  echo "k6 already present: $BIN"
  "$BIN" version
  exit 0
fi

mkdir -p "$DEST"
TARBALL="$DEST/k6-v$VERSION-$PLATFORM.tar.gz"
URL="https://github.com/grafana/k6/releases/download/v$VERSION/k6-v$VERSION-$PLATFORM.tar.gz"

echo "downloading k6 v$VERSION ..."
curl -sSLf -o "$TARBALL" "$URL"

# Verify BEFORE extracting, not after: extracting an unverified archive has
# already written whatever it contained to disk.
echo "$SHA256  $TARBALL" | sha256sum --check --status || {
  echo "checksum mismatch for $TARBALL -- refusing to extract" >&2
  rm -f "$TARBALL"
  exit 1
}

tar xzf "$TARBALL" -C "$DEST"
echo "k6 installed: $BIN"
"$BIN" version
