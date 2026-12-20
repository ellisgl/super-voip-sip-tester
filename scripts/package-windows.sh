#!/usr/bin/env bash
# Windows: svst.exe (with icon and version resource) + svst-cli.exe + the MinGW DLLs they
# need, as an NSIS installer and a .zip, in bin/dist/. Run from an MSYS2 UCRT64 shell
# (packages: gcc, pkgconf, opus, nsis, zip) through `make package-windows`.
#
# Signing (optional): WINDOWS_SIGN_PFX (path to a .pfx) and WINDOWS_SIGN_PASSWORD sign
# the executables and the installer with signtool (Windows SDK).
set -euo pipefail
cd "$(dirname "$0")/.."
: "${VERSION:?}" "${PKG_VERSION:?}"
WAILS3=${WAILS3:-wails3}
out=bin/dist
mkdir -p "$out"

# Windows wants four numbers: 1.2.3 -> 1.2.3.0 (dev builds: 0.0.0.0).
winver=$(echo "$PKG_VERSION" | sed -E 's/[~+-].*//')
[[ "$winver" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || winver=0.0.0

# Icon, manifest and version info, linked in from a .syso next to main.go.
sed "s/@VERSION@/$winver/g" build/windows/info.json >bin/info.json
sed "s/@VERSION@/$winver.0/g" build/windows/svst.exe.manifest >bin/svst.exe.manifest
"$WAILS3" generate syso -arch amd64 -icon build/windows/icon.ico -manifest bin/svst.exe.manifest \
  -info bin/info.json -out cmd/svst/rsrc_windows_amd64.syso
trap 'rm -f cmd/svst/rsrc_windows_amd64.syso' EXIT

make all VERSION="$VERSION" OUT=bin/svst.exe CLI=bin/svst-cli.exe APP_LDFLAGS="-H windowsgui"

stage=$(mktemp -d)
dir=svst-$VERSION-windows-amd64
src="$stage/$dir"
mkdir -p "$src/scenarios"
cp bin/svst.exe bin/svst-cli.exe "$src/"
cp LICENSE "$src/LICENSE.txt"
cp THIRD_PARTY_NOTICES "$src/THIRD_PARTY_NOTICES.txt"
cp scenarios/*.yaml scenarios/README.md "$src/scenarios/"

# The DLLs from MSYS2 the executables load (libopus and its runtime).
for exe in "$src"/*.exe; do
  ldd "$exe" | awk '/\/ucrt64\// {print $3}'
done | sort -u | while read -r dll; do
  cp "$dll" "$src/"
done
ls "$src"

if [ -n "${WINDOWS_SIGN_PFX:-}" ]; then
  for exe in "$src"/*.exe; do
    signtool.exe sign //fd SHA256 //tr http://timestamp.digicert.com //td SHA256 \
      //f "$(cygpath -w "$WINDOWS_SIGN_PFX")" //p "$WINDOWS_SIGN_PASSWORD" "$(cygpath -w "$exe")"
  done
fi

setup="$out/svst-$VERSION-windows-amd64-setup.exe"
(cd build/windows && makensis -V2 -DVERSION="$winver" -DSRC="$(cygpath -w "$src")" \
  -DOUTFILE="$(cygpath -w "$PWD/../../$setup")" installer.nsi)
if [ -n "${WINDOWS_SIGN_PFX:-}" ]; then
  signtool.exe sign //fd SHA256 //tr http://timestamp.digicert.com //td SHA256 \
    //f "$(cygpath -w "$WINDOWS_SIGN_PFX")" //p "$WINDOWS_SIGN_PASSWORD" "$(cygpath -w "$setup")"
fi

(cd "$stage" && zip -qr - "$dir") >"$out/$dir.zip"
rm -rf "$stage"
ls -l "$out"
