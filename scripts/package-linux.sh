#!/usr/bin/env bash
# Linux packages from bin/svst and bin/svst-cli (built by `make all`): .deb, .rpm, Arch
# package and a .tar.gz, in bin/dist/. Run through `make package-linux`.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${VERSION:?}" "${PKG_VERSION:?}"
WAILS3=${WAILS3:-wails3}
export PKG_VERSION GOARCH=${GOARCH:-$(go env GOARCH)}
out=bin/dist
mkdir -p "$out"

# wails3 names them svst.<ext>: give them versioned names.
for f in deb:deb rpm:rpm archlinux:pkg.tar.zst; do
  "$WAILS3" tool package -format "${f%%:*}" -config build/linux/nfpm/nfpm.yaml -name svst -out "$out"
  mv "$out/svst.${f#*:}" "$out/svst_${PKG_VERSION}_${GOARCH}.${f#*:}"
done

dir=svst-$VERSION-linux-$GOARCH
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/$dir/scenarios"
cp bin/svst bin/svst-cli LICENSE THIRD_PARTY_NOTICES build/linux/svst.desktop build/linux/svst.png "$stage/$dir/"
cp scenarios/*.yaml scenarios/README.md "$stage/$dir/scenarios/"
tar -C "$stage" -czf "$out/$dir.tar.gz" "$dir"
ls -l "$out"
