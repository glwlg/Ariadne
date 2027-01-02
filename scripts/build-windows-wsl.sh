#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
unset GOOS GOARCH

node --input-type=commonjs <<'NODE'
const fs = require('node:fs');
const crypto = require('node:crypto');
const path = require('node:path');
try {
  const script = fs.readFileSync('scripts/build-uxplay.ps1', 'utf8');
  const commit = script.match(/^\$sourceCommit = '([0-9a-f]{40})'/m)?.[1];
  const revision = script.match(/^\$bundleRevision = (\d+)/m)?.[1];
  if (!commit || !revision) throw new Error('Cannot read the UxPlay source version from scripts/build-uxplay.ps1');
  const inputs = [
    'scripts/build-uxplay.ps1', 'scripts/uxplay/fancun-window.c',
    'scripts/uxplay/fancun-window.h', 'scripts/uxplay/fancun.rc',
    'scripts/uxplay/test-window-branding.c', 'scripts/uxplay/test-mdns-windows.c',
    'assets/logo.ico',
  ];
  const fingerprint = inputs.map(file => crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex').toUpperCase()).join(':');
  const runtime = 'bin/uxplay';
  const manifest = JSON.parse(fs.readFileSync(path.join(runtime, 'runtime.json'), 'utf8').replace(/^\uFEFF/, ''));
  if (manifest.sourceCommit !== commit || Number(manifest.bundleRevision) !== Number(revision) || manifest.buildInputs !== fingerprint) {
    throw new Error('UxPlay runtime does not match the current source inputs');
  }
  for (const file of ['uxplay.exe', 'gst-inspect-1.0.exe', 'libexec/gstreamer-1.0/gst-plugin-scanner.exe']) {
    if (!fs.statSync(path.join(runtime, file)).isFile()) throw new Error(`Missing UxPlay runtime file: ${file}`);
  }
  console.log('UxPlay runtime matches the current source inputs.');
} catch (error) {
  console.error(`UxPlay runtime check failed: ${error.message}\nRebuild and copy the Windows UxPlay runtime as described in README.md.`);
  process.exit(1);
}
NODE

# Build and test native Rust file-search engine DLL (fancun_search.dll)
export PATH="$HOME/.cargo/bin:$PATH"
RUST_SYSROOT=$(rustc --print sysroot)
export PATH="${RUST_SYSROOT}/lib/rustlib/x86_64-unknown-linux-gnu/bin:$PATH"
(
  cd native/fancun-search
  cargo test --release
  MSVC_LIB=$(ls -d "/mnt/c/Program Files (x86)/Microsoft Visual Studio/2022"/*/VC/Tools/MSVC/*/lib/x64 | sort -V | tail -n 1)
  UCRT_LIB=$(ls -d "/mnt/c/Program Files (x86)/Windows Kits/10/Lib"/*/ucrt/x64 | sort -V | tail -n 1)
  UM_LIB=$(ls -d "/mnt/c/Program Files (x86)/Windows Kits/10/Lib"/*/um/x64 | sort -V | tail -n 1)
  SEP=$(printf '\x1f')
  CARGO_ENCODED_RUSTFLAGS="-C${SEP}target-feature=+crt-static${SEP}-C${SEP}linker=rust-lld${SEP}-C${SEP}linker-flavor=lld-link${SEP}-C${SEP}link-arg=/LIBPATH:${MSVC_LIB}${SEP}-C${SEP}link-arg=/LIBPATH:${UCRT_LIB}${SEP}-C${SEP}link-arg=/LIBPATH:${UM_LIB}" \
    cargo build --release --target x86_64-pc-windows-msvc
)
rm -rf -- bin/file-search
mkdir -p bin/file-search
cp native/fancun-search/target/x86_64-pc-windows-msvc/release/fancun_search.dll bin/file-search/fancun_search.dll

# Build and test native Rust disk-radar engine DLL (fancun_diskradar.dll)
(
  cd native/fancun-diskradar
  cargo test --release
  MSVC_LIB=$(ls -d "/mnt/c/Program Files (x86)/Microsoft Visual Studio/2022"/*/VC/Tools/MSVC/*/lib/x64 | sort -V | tail -n 1)
  UCRT_LIB=$(ls -d "/mnt/c/Program Files (x86)/Windows Kits/10/Lib"/*/ucrt/x64 | sort -V | tail -n 1)
  UM_LIB=$(ls -d "/mnt/c/Program Files (x86)/Windows Kits/10/Lib"/*/um/x64 | sort -V | tail -n 1)
  SEP=$(printf '\x1f')
  CARGO_ENCODED_RUSTFLAGS="-C${SEP}target-feature=+crt-static${SEP}-C${SEP}linker=rust-lld${SEP}-C${SEP}linker-flavor=lld-link${SEP}-C${SEP}link-arg=/LIBPATH:${MSVC_LIB}${SEP}-C${SEP}link-arg=/LIBPATH:${UCRT_LIB}${SEP}-C${SEP}link-arg=/LIBPATH:${UM_LIB}" \
    cargo build --release --target x86_64-pc-windows-msvc
)
rm -rf -- bin/disk-radar
mkdir -p bin/disk-radar
cp native/fancun-diskradar/target/x86_64-pc-windows-msvc/release/fancun_diskradar.dll bin/disk-radar/fancun_diskradar.dll

# Build and test native Rust anydoc document-parser DLL (fancun_docparse.dll)
(
  cd native/fancun-docparse
  cargo test --release
  MSVC_LIB=$(ls -d "/mnt/c/Program Files (x86)/Microsoft Visual Studio/2022"/*/VC/Tools/MSVC/*/lib/x64 | sort -V | tail -n 1)
  UCRT_LIB=$(ls -d "/mnt/c/Program Files (x86)/Windows Kits/10/Lib"/*/ucrt/x64 | sort -V | tail -n 1)
  UM_LIB=$(ls -d "/mnt/c/Program Files (x86)/Windows Kits/10/Lib"/*/um/x64 | sort -V | tail -n 1)
  SEP=$(printf '\x1f')
  CARGO_ENCODED_RUSTFLAGS="-C${SEP}target-feature=+crt-static${SEP}-C${SEP}linker=rust-lld${SEP}-C${SEP}linker-flavor=lld-link${SEP}-C${SEP}link-arg=/LIBPATH:${MSVC_LIB}${SEP}-C${SEP}link-arg=/LIBPATH:${UCRT_LIB}${SEP}-C${SEP}link-arg=/LIBPATH:${UM_LIB}" \
    cargo build --release --target x86_64-pc-windows-msvc
)
mkdir -p bin/doc-parse
cp native/fancun-docparse/target/x86_64-pc-windows-msvc/release/fancun_docparse.dll bin/doc-parse/fancun_docparse.dll

dotnet run --project native/Fancun.CaptureHost.Tests/Fancun.CaptureHost.Tests.csproj -c Release
dotnet run --project native/Fancun.iPhoneControl.Tests/Fancun.iPhoneControl.Tests.csproj -c Release
rm -rf -- bin/native-capture bin/iphone-control
dotnet publish native/Fancun.CaptureHost/Fancun.CaptureHost.csproj -c Release -r win-x64 --self-contained true \
  -p:EnableWindowsTargeting=true -p:PublishSingleFile=true -p:EnableCompressionInSingleFile=true \
  -p:IncludeNativeLibrariesForSelfExtract=true -p:DebugType=none -p:DebugSymbols=false -o bin/native-capture
dotnet publish native/Fancun.iPhoneControl/Fancun.iPhoneControl.csproj -c Release -r win-x64 --self-contained true \
  -p:EnableWindowsTargeting=true -p:PublishSingleFile=true -p:EnableCompressionInSingleFile=true \
  -p:IncludeNativeLibrariesForSelfExtract=true -p:DebugType=none -p:DebugSymbols=false -o bin/iphone-control
go run github.com/tc-hib/go-winres@v0.3.3 make --in winres/winres.json --arch amd64 --out fancun_resource.syso --no-suffix
go run github.com/tc-hib/go-winres@v0.3.3 make --in winres/viewer-winres.json --arch amd64 --out cmd/fancun-viewer/fancun_viewer_resource
go run github.com/tc-hib/go-winres@v0.3.3 make --in winres/share-target-winres.json --arch amd64 --out cmd/fancun-share-target/fancun_share_target_resource
version=${FANCUN_VERSION:-dev}
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags mygo_noinspector -trimpath -ldflags="-H windowsgui -s -w -X main.appVersion=$version -X github.com/egoist/mygo.production=1" -o bin/fancun.exe .
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags mygo_noinspector -trimpath -ldflags="-H windowsgui -s -w -X github.com/egoist/mygo.production=1" -o bin/fancun-viewer.exe ./cmd/fancun-viewer
rm -rf -- bin/share-target
mkdir -p bin/share-target
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-H windowsgui -s -w" -o bin/share-target/FancunShareTarget.exe ./cmd/fancun-share-target
cp sharetarget/AppxManifest.xml bin/share-target/AppxManifest.xml
cp sharetarget/FancunShareTarget.exe.manifest bin/share-target/FancunShareTarget.exe.manifest
cp -R sharetarget/Assets bin/share-target/Assets
go run ./cmd/releasepack -version "$version" > /dev/null
printf 'Windows installer and checksum: dist/release/FancunSetup-%s-windows-x64.exe, dist/release/SHA256SUMS\n' "$version"
