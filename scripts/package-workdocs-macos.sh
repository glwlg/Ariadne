#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-dev}"
OUT_DIR="${2:-dist/workdocs-release}"
CLEAN_VERSION="${VERSION#workdocs-}"
CLEAN_VERSION="${CLEAN_VERSION#v}"
if [[ -z "${CLEAN_VERSION}" ]]; then
  CLEAN_VERSION="dev"
fi
PLIST_VERSION="${CLEAN_VERSION}"
if [[ "${PLIST_VERSION}" == "dev" ]]; then
  PLIST_VERSION="0.0.0"
fi

APP_NAME="方寸安全工作台"
BUNDLE_ID="io.fancun.workdocs"
BIN_NAME="fancun-workdocs"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${REPO_ROOT}"

mkdir -p "${OUT_DIR}"
ABS_OUT_DIR="$(cd "${OUT_DIR}" && pwd)"

STAGE_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "${STAGE_DIR}"
}
trap cleanup EXIT

echo "Building macOS arm64 binary (${CLEAN_VERSION})..."
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build \
  -tags mygo_noinspector \
  -trimpath \
  -ldflags="-s -w -X main.appVersion=${CLEAN_VERSION} -X github.com/egoist/mygo.production=1" \
  -o "${STAGE_DIR}/${BIN_NAME}-arm64" \
  ./cmd/fancun-workdocs

echo "Building macOS amd64 binary (${CLEAN_VERSION})..."
GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build \
  -tags mygo_noinspector \
  -trimpath \
  -ldflags="-s -w -X main.appVersion=${CLEAN_VERSION} -X github.com/egoist/mygo.production=1" \
  -o "${STAGE_DIR}/${BIN_NAME}-amd64" \
  ./cmd/fancun-workdocs

APP_DIR="${STAGE_DIR}/${APP_NAME}.app"
mkdir -p "${APP_DIR}/Contents/MacOS" "${APP_DIR}/Contents/Resources"

if command -v lipo >/dev/null 2>&1; then
  echo "Merging Universal Binary with lipo..."
  lipo -create -output "${APP_DIR}/Contents/MacOS/${BIN_NAME}" \
    "${STAGE_DIR}/${BIN_NAME}-arm64" \
    "${STAGE_DIR}/${BIN_NAME}-amd64"
else
  echo "ERROR: lipo is required on macOS to assemble universal binary" >&2
  exit 1
fi
chmod +x "${APP_DIR}/Contents/MacOS/${BIN_NAME}"

# Bundle Universal native Rust anydoc + PDFium libraries (Contents/Frameworks)
FRAMEWORKS_DIR="${APP_DIR}/Contents/Frameworks"
mkdir -p "${FRAMEWORKS_DIR}"
if [[ -f "${REPO_ROOT}/native/fancun-docparse/Cargo.toml" ]] && command -v cargo >/dev/null 2>&1; then
  echo "Building macOS Universal native Rust anydoc parser (libfancun_docparse.dylib)..."
  (
    cd "${REPO_ROOT}/native/fancun-docparse"
    cargo build --release --target aarch64-apple-darwin
    cargo build --release --target x86_64-apple-darwin
  )
  lipo -create -output "${FRAMEWORKS_DIR}/libfancun_docparse.dylib" \
    "${REPO_ROOT}/native/fancun-docparse/target/aarch64-apple-darwin/release/libfancun_docparse.dylib" \
    "${REPO_ROOT}/native/fancun-docparse/target/x86_64-apple-darwin/release/libfancun_docparse.dylib"
  install_name_tool -id "@rpath/libfancun_docparse.dylib" "${FRAMEWORKS_DIR}/libfancun_docparse.dylib" || true
fi
if command -v curl >/dev/null 2>&1; then
  echo "Downloading pinned PDFium macOS arm64 + x64 binaries (chromium/7713)..."
  PDFIUM_TMP="${STAGE_DIR}/pdfium-macos"
  mkdir -p "${PDFIUM_TMP}/arm64" "${PDFIUM_TMP}/x64"
  if curl -fsSL "https://github.com/bblanchon/pdfium-binaries/releases/download/chromium%2F7713/pdfium-mac-arm64.tgz" -o "${PDFIUM_TMP}/arm64.tgz" && \
     curl -fsSL "https://github.com/bblanchon/pdfium-binaries/releases/download/chromium%2F7713/pdfium-mac-x64.tgz" -o "${PDFIUM_TMP}/x64.tgz"; then
    tar -xzf "${PDFIUM_TMP}/arm64.tgz" -C "${PDFIUM_TMP}/arm64" lib/libpdfium.dylib || true
    tar -xzf "${PDFIUM_TMP}/x64.tgz" -C "${PDFIUM_TMP}/x64" lib/libpdfium.dylib || true
    if [[ -f "${PDFIUM_TMP}/arm64/lib/libpdfium.dylib" && -f "${PDFIUM_TMP}/x64/lib/libpdfium.dylib" ]]; then
      lipo -create -output "${FRAMEWORKS_DIR}/libpdfium.dylib" \
        "${PDFIUM_TMP}/arm64/lib/libpdfium.dylib" \
        "${PDFIUM_TMP}/x64/lib/libpdfium.dylib"
      install_name_tool -id "@rpath/libpdfium.dylib" "${FRAMEWORKS_DIR}/libpdfium.dylib" || true
    fi
  fi
fi

# Build macOS AppIcon.icns from assets/logo-work-docs.png
ICONSET_DIR="${STAGE_DIR}/AppIcon.iconset"
mkdir -p "${ICONSET_DIR}"
SRC_PNG="${REPO_ROOT}/assets/logo-work-docs.png"
if command -v sips >/dev/null 2>&1 && command -v iconutil >/dev/null 2>&1; then
  sips -z 16 16     "${SRC_PNG}" --out "${ICONSET_DIR}/icon_16x16.png" >/dev/null
  sips -z 32 32     "${SRC_PNG}" --out "${ICONSET_DIR}/icon_16x16@2x.png" >/dev/null
  sips -z 32 32     "${SRC_PNG}" --out "${ICONSET_DIR}/icon_32x32.png" >/dev/null
  sips -z 64 64     "${SRC_PNG}" --out "${ICONSET_DIR}/icon_32x32@2x.png" >/dev/null
  sips -z 128 128   "${SRC_PNG}" --out "${ICONSET_DIR}/icon_128x128.png" >/dev/null
  sips -z 256 256   "${SRC_PNG}" --out "${ICONSET_DIR}/icon_128x128@2x.png" >/dev/null
  sips -z 256 256   "${SRC_PNG}" --out "${ICONSET_DIR}/icon_256x256.png" >/dev/null
  sips -z 512 512   "${SRC_PNG}" --out "${ICONSET_DIR}/icon_256x256@2x.png" >/dev/null
  sips -z 512 512   "${SRC_PNG}" --out "${ICONSET_DIR}/icon_512x512.png" >/dev/null
  sips -z 1024 1024 "${SRC_PNG}" --out "${ICONSET_DIR}/icon_512x512@2x.png" >/dev/null
  iconutil -c icns "${ICONSET_DIR}" -o "${APP_DIR}/Contents/Resources/AppIcon.icns"
fi

cat > "${APP_DIR}/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>zh_CN</string>
  <key>CFBundleDisplayName</key>
  <string>${APP_NAME}</string>
  <key>CFBundleExecutable</key>
  <string>${BIN_NAME}</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>${BUNDLE_ID}</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>${APP_NAME}</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${PLIST_VERSION}</string>
  <key>CFBundleVersion</key>
  <string>${PLIST_VERSION}</string>
  <key>LSMinimumSystemVersion</key>
  <string>12.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>NSAppTransportSecurity</key>
  <dict>
    <key>NSAllowsLocalNetworking</key>
    <true/>
  </dict>
</dict>
</plist>
EOF

# Sign the .app bundle (Developer ID when configured, otherwise ad-hoc)
SIGN_IDENTITY="${APPLE_SIGN_IDENTITY:-}"
if [[ -n "${SIGN_IDENTITY}" ]]; then
  echo "Signing ${APP_NAME}.app with Developer ID..."
  codesign --force --deep --options runtime --timestamp --sign "${SIGN_IDENTITY}" "${APP_DIR}"
else
  echo "Ad-hoc signing ${APP_NAME}.app..."
  codesign --force --deep --sign - "${APP_DIR}"
fi

ZIP_DST="${ABS_OUT_DIR}/FancunWorkDocs-${CLEAN_VERSION}-macos-universal.zip"
DMG_DST="${ABS_OUT_DIR}/FancunWorkDocs-${CLEAN_VERSION}-macos-universal.dmg"
rm -f "${ZIP_DST}" "${DMG_DST}"

echo "Creating macOS ZIP archive..."
ditto -c -k --sequesterRsrc --keepParent "${APP_DIR}" "${ZIP_DST}"

echo "Creating macOS DMG disk image..."
DMG_STAGE="${STAGE_DIR}/dmg"
mkdir -p "${DMG_STAGE}"
cp -R "${APP_DIR}" "${DMG_STAGE}/${APP_NAME}.app"
ln -s /Applications "${DMG_STAGE}/Applications"
hdiutil create -volname "${APP_NAME}" -srcfolder "${DMG_STAGE}" -ov -format UDZO "${DMG_DST}"

if [[ -n "${SIGN_IDENTITY}" ]]; then
  codesign --force --timestamp --sign "${SIGN_IDENTITY}" "${DMG_DST}"
fi

# Optional Apple Notarization when credentials are provided via CI secrets
if [[ -n "${SIGN_IDENTITY}" && -n "${APPLE_ID:-}" && -n "${APPLE_APP_PASSWORD:-}" && -n "${APPLE_TEAM_ID:-}" ]]; then
  echo "Submitting DMG for Apple notarization..."
  xcrun notarytool submit "${DMG_DST}" \
    --apple-id "${APPLE_ID}" \
    --password "${APPLE_APP_PASSWORD}" \
    --team-id "${APPLE_TEAM_ID}" \
    --wait
  xcrun stapler staple "${DMG_DST}"
fi

(
  cd "${ABS_OUT_DIR}"
  shasum -a 256 "$(basename "${DMG_DST}")" "$(basename "${ZIP_DST}")" > SHA256SUMS-macos.txt
)

echo "macOS artifacts ready in ${ABS_OUT_DIR}:"
ls -lh "${DMG_DST}" "${ZIP_DST}" "${ABS_OUT_DIR}/SHA256SUMS-macos.txt"
