#!/usr/bin/env bash
# macOS: bin/svst -> "Super VoIP SIP Tester.app" in a .dmg (bin/dist/). Run through
# `make package-macos` on a Mac with Homebrew's opus and dylibbundler.
#
# Signing (optional; otherwise the app is signed ad hoc and Gatekeeper warns once):
#   MACOS_SIGN_IDENTITY   "Developer ID Application: Name (TEAMID)", in the keychain
#   Notarization, also optional, needs the identity and:
#   APPLE_ID, APPLE_TEAM_ID, APPLE_APP_PASSWORD (an app-specific password)
set -euo pipefail
cd "$(dirname "$0")/.."
: "${VERSION:?}" "${PKG_VERSION:?}"
arch=$(uname -m)
[ "$arch" = x86_64 ] && arch=amd64
out=bin/dist
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$out"

app="$stage/Super VoIP SIP Tester.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$app/Contents/Frameworks"
cp bin/svst bin/svst-cli "$app/Contents/MacOS/"
cp build/darwin/icons.icns "$app/Contents/Resources/"
# CFBundleVersion must be numbers and dots.
plistver=$(echo "$PKG_VERSION" | sed -E 's/[~+-].*//')
sed "s/@VERSION@/$plistver/g" build/darwin/Info.plist >"$app/Contents/Info.plist"
mkdir -p "$app/Contents/Resources/scenarios"
cp LICENSE THIRD_PARTY_NOTICES "$app/Contents/Resources/"
cp scenarios/*.yaml scenarios/README.md "$app/Contents/Resources/scenarios/"

# Ship Homebrew's libopus inside the bundle.
for bin in svst svst-cli; do
  dylibbundler -of -b -cd -ns -x "$app/Contents/MacOS/$bin" -d "$app/Contents/Frameworks" -p @executable_path/../Frameworks/
done
if otool -L "$app/Contents/MacOS/svst" | grep -E '/(opt|usr/local)/'; then
  echo "error: the app still links Homebrew libraries" >&2
  exit 1
fi

if [ -n "${MACOS_SIGN_IDENTITY:-}" ]; then
  sign=(codesign --force --timestamp --options runtime --sign "$MACOS_SIGN_IDENTITY")
else
  echo "MACOS_SIGN_IDENTITY not set: signing ad hoc (not notarized)"
  sign=(codesign --force --sign -)
fi
for lib in "$app"/Contents/Frameworks/*.dylib; do
  [ -e "$lib" ] && "${sign[@]}" "$lib"
done
"${sign[@]}" "$app/Contents/MacOS/svst-cli"
"${sign[@]}" --entitlements build/darwin/entitlements.plist "$app"
codesign --verify --deep --strict "$app"

dmg="$out/svst-$VERSION-macos-$arch.dmg"
dmgdir="$stage/dmg"
mkdir -p "$dmgdir"
mv "$app" "$dmgdir/"
ln -s /Applications "$dmgdir/Applications"
# hdiutil sometimes fails with "Resource busy" (seen on CI runners): retry.
for try in 1 2 3 4 5; do
  hdiutil create -volname "Super VoIP SIP Tester" -srcfolder "$dmgdir" -fs HFS+ -format UDZO -ov "$dmg" && break
  [ "$try" = 5 ] && exit 1
  echo "hdiutil failed (try $try), retrying"; sleep $((try * 5))
done
if [ -n "${MACOS_SIGN_IDENTITY:-}" ]; then
  codesign --force --timestamp --sign "$MACOS_SIGN_IDENTITY" "$dmg"
fi

if [ -n "${MACOS_SIGN_IDENTITY:-}" ] && [ -n "${APPLE_ID:-}" ] && [ -n "${APPLE_TEAM_ID:-}" ] && [ -n "${APPLE_APP_PASSWORD:-}" ]; then
  xcrun notarytool submit "$dmg" --apple-id "$APPLE_ID" --team-id "$APPLE_TEAM_ID" --password "$APPLE_APP_PASSWORD" --wait
  xcrun stapler staple "$dmg"
else
  echo "notarization skipped (needs MACOS_SIGN_IDENTITY, APPLE_ID, APPLE_TEAM_ID, APPLE_APP_PASSWORD)"
fi
ls -l "$out"
