#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-dev}"
OUT_DIR="${2:-dist/workdocs-release}"
CLEAN_VERSION="${VERSION#workdocs-}"
CLEAN_VERSION="${CLEAN_VERSION#v}"
if [[ -z "${CLEAN_VERSION}" ]]; then
  CLEAN_VERSION="dev"
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${REPO_ROOT}"

to_native_path() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -m "$1"
  else
    printf '%s' "$1"
  fi
}

mkdir -p "${OUT_DIR}"
ABS_OUT_DIR="$(cd "${OUT_DIR}" && pwd)"

STAGE_DIR="${REPO_ROOT}/.workdocs-win-stage-$$"
mkdir -p "${STAGE_DIR}"
SYSO_FILE="${REPO_ROOT}/cmd/fancun-workdocs/workdocs_resource.syso"
cleanup() {
  rm -rf "${STAGE_DIR}"
  rm -f "${SYSO_FILE}"
}
trap cleanup EXIT

NATIVE_SYSO="$(to_native_path "${SYSO_FILE}")"
NATIVE_ICON="$(to_native_path "${REPO_ROOT}/assets/logo-work-docs.ico")"

# Embed WorkDocs icon + PerMonitorV2 DPI manifest into fancunworkdocs.exe
cp "${REPO_ROOT}/assets/logo-work-docs.ico" "${STAGE_DIR}/logo-work-docs.ico"
cat > "${STAGE_DIR}/winres.json" <<EOF
{
  "RT_GROUP_ICON": {
    "APP": {
      "0000": "logo-work-docs.ico"
    }
  },
  "RT_MANIFEST": {
    "#1": {
      "0409": {
        "identity": {
          "name": "FancunWorkDocs",
          "version": "0.0.0.0"
        },
        "description": "方寸安全工作台",
        "minimum-os": "win10",
        "execution-level": "as invoker",
        "ui-access": false,
        "auto-elevate": false,
        "dpi-awareness": "permonitorv2",
        "long-path-aware": true,
        "use-common-controls-v6": true
      }
    }
  },
  "RT_VERSION": {
    "#1": {
      "0000": {
        "fixed": {
          "file_version": "0.0.0.0",
          "product_version": "0.0.0.0"
        },
        "info": {
          "0409": {
            "CompanyName": "Fancun",
            "FileDescription": "方寸安全工作台",
            "FileVersion": "0.0.0.0",
            "InternalName": "fancunworkdocs",
            "LegalCopyright": "Fancun contributors",
            "OriginalFilename": "fancunworkdocs.exe",
            "ProductName": "FancunWorkDocs",
            "ProductVersion": "${CLEAN_VERSION}"
          }
        }
      }
    }
  }
}
EOF

(
  cd "${STAGE_DIR}"
  go run github.com/tc-hib/go-winres@v0.3.3 make --in winres.json --arch amd64 --out "${NATIVE_SYSO}" --no-suffix
)

EXE_OUT="${STAGE_DIR}/fancunworkdocs.exe"
NATIVE_EXE_OUT="$(to_native_path "${EXE_OUT}")"
echo "Building Windows x64 standalone binary (${CLEAN_VERSION})..."
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -tags mygo_noinspector \
  -trimpath \
  -ldflags="-H windowsgui -s -w -X main.appVersion=${CLEAN_VERSION} -X github.com/egoist/mygo.production=1" \
  -o "${NATIVE_EXE_OUT}" \
  ./cmd/fancun-workdocs

# Optional: build & bundle native Windows screenshot redaction host (Fancun.CaptureHost.exe)
CAPTURE_PROJ="${REPO_ROOT}/native/Fancun.CaptureHost/Fancun.CaptureHost.csproj"
if [[ -f "${CAPTURE_PROJ}" ]] && command -v dotnet >/dev/null 2>&1; then
  echo "Building Windows native screenshot redaction host (Fancun.CaptureHost)..."
  NATIVE_CAP_OUT="$(to_native_path "${STAGE_DIR}/native-capture")"
  dotnet publish "$(to_native_path "${CAPTURE_PROJ}")" -c Release -r win-x64 --self-contained true \
    -p:PublishSingleFile=true -p:IncludeNativeLibrariesForSelfExtract=true \
    -p:PublishReadyToRun=false -p:DebugType=None -p:DebugSymbols=false \
    -o "${NATIVE_CAP_OUT}"
fi

# Build & bundle native Rust anydoc + PDFium document parsing engine (doc-parse/)
DOCPARSE_DIR="${STAGE_DIR}/doc-parse"
mkdir -p "${DOCPARSE_DIR}"
if [[ -f "${REPO_ROOT}/bin/doc-parse/fancun_docparse.dll" ]]; then
  cp "${REPO_ROOT}/bin/doc-parse/fancun_docparse.dll" "${DOCPARSE_DIR}/fancun_docparse.dll"
elif [[ -f "${REPO_ROOT}/native/fancun-docparse/Cargo.toml" ]] && command -v cargo >/dev/null 2>&1; then
  echo "Building native Rust anydoc parser (fancun_docparse.dll)..."
  (
    cd "${REPO_ROOT}/native/fancun-docparse"
    cargo build --release
  )
  if [[ -f "${REPO_ROOT}/native/fancun-docparse/target/release/fancun_docparse.dll" ]]; then
    cp "${REPO_ROOT}/native/fancun-docparse/target/release/fancun_docparse.dll" "${DOCPARSE_DIR}/fancun_docparse.dll"
  fi
fi
if [[ -f "${REPO_ROOT}/bin/doc-parse/pdfium.dll" ]]; then
  cp "${REPO_ROOT}/bin/doc-parse/pdfium.dll" "${DOCPARSE_DIR}/pdfium.dll"
elif command -v curl >/dev/null 2>&1; then
  echo "Downloading pinned PDFium Windows x64 DLL (chromium/7713)..."
  PDFIUM_TMP="${STAGE_DIR}/pdfium-tmp"
  mkdir -p "${PDFIUM_TMP}"
  if curl -fsSL "https://github.com/bblanchon/pdfium-binaries/releases/download/chromium%2F7713/pdfium-win-x64.tgz" -o "${PDFIUM_TMP}/pdfium.tgz"; then
    tar -xzf "${PDFIUM_TMP}/pdfium.tgz" -C "${PDFIUM_TMP}" bin/pdfium.dll && cp "${PDFIUM_TMP}/bin/pdfium.dll" "${DOCPARSE_DIR}/pdfium.dll" || true
  fi
  rm -rf "${PDFIUM_TMP}"
fi

PACK_DIR="${STAGE_DIR}/pack"
mkdir -p "${PACK_DIR}"
NATIVE_PACK_DIR="$(to_native_path "${PACK_DIR}")"

echo "Packaging Windows Setup EXE + Portable ZIP..."
go run ./cmd/releasepack \
  -standalone \
  -product "FancunWorkDocs" \
  -display-name "方寸安全工作台" \
  -version "${CLEAN_VERSION}" \
  -exe "${NATIVE_EXE_OUT}" \
  -icon "${NATIVE_ICON}" \
  -output "${NATIVE_PACK_DIR}" \
  -keep-zip > "${STAGE_DIR}/manifest.json"

SETUP_SRC="${PACK_DIR}/FancunWorkDocsSetup-${CLEAN_VERSION}-windows-x64.exe"
ZIP_SRC="${PACK_DIR}/fancunworkdocs-${CLEAN_VERSION}-windows-x64.zip"

SETUP_DST="${ABS_OUT_DIR}/FancunWorkDocsSetup-${CLEAN_VERSION}-windows-x64.exe"
PORTABLE_DST="${ABS_OUT_DIR}/FancunWorkDocs-${CLEAN_VERSION}-windows-x64-portable.zip"

cp "${SETUP_SRC}" "${SETUP_DST}"
cp "${ZIP_SRC}" "${PORTABLE_DST}"

(
  cd "${ABS_OUT_DIR}"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$(basename "${SETUP_DST}")" "$(basename "${PORTABLE_DST}")" > SHA256SUMS-windows.txt
  else
    shasum -a 256 "$(basename "${SETUP_DST}")" "$(basename "${PORTABLE_DST}")" > SHA256SUMS-windows.txt
  fi
)

echo "Windows artifacts ready in ${ABS_OUT_DIR}:"
ls -lh "${SETUP_DST}" "${PORTABLE_DST}" "${ABS_OUT_DIR}/SHA256SUMS-windows.txt"
