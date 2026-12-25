#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

wails_version=$(go list -m -f '{{.Version}}' github.com/wailsapp/wails/v3)
wails_dir=$(go list -m -f '{{.Dir}}' github.com/wailsapp/wails/v3)
work_root="$PWD/.cache/wails-v3"
work_file="$PWD/.cache/wails-patch.work"
stamp_file="$work_root/.fancun-patch-stamp"

patches=(
  "third_party/wails-patches/window_native.go:pkg/fluidui/window/window_native.go"
  "third_party/wails-patches/typesetting_font/font.go:internal/fluidui/typesetting/font/font.go"
  "third_party/wails-patches/typesetting_font/glyphs.go:internal/fluidui/typesetting/font/glyphs.go"
  "third_party/wails-patches/typesetting_font/metrics.go:internal/fluidui/typesetting/font/metrics.go"
  "third_party/wails-patches/typesetting_font/renderer.go:internal/fluidui/typesetting/font/renderer.go"
  "third_party/wails-patches/atlas/image.go:internal/fluidui/gpu/internal/atlas/image.go"
  "third_party/wails-patches/directx/fluid_host_windows.go:internal/fluidui/gpu/internal/graphicsdriver/directx/fluid_host_windows.go"
)

patch_files=()
for entry in "${patches[@]}"; do
  src="$PWD/${entry%%:*}"
  if [[ ! -f "$src" ]]; then
    printf 'Missing Wails patch source: %s\n' "$src" >&2
    exit 1
  fi
  patch_files+=("$src")
done

patch_hash=$(sha256sum "${patch_files[@]}" | sha256sum | awk '{print $1}')
expected_stamp="${wails_version}:${patch_hash}"

if [[ ! -f "$stamp_file" ]] || [[ "$(cat "$stamp_file")" != "$expected_stamp" ]]; then
  rm -rf "$work_root"
  mkdir -p "$PWD/.cache"
  cp -r "$wails_dir" "$work_root"
  chmod -R u+w "$work_root"
  for entry in "${patches[@]}"; do
    src="$PWD/${entry%%:*}"
    dst="$work_root/${entry#*:}"
    cp "$src" "$dst"
  done
  printf '%s' "$expected_stamp" > "$stamp_file"
fi

cat > "$work_file" <<EOF
go 1.27.0

use $PWD

replace github.com/wailsapp/wails/v3 => $work_root
EOF

printf '%s\n' "$work_file"
