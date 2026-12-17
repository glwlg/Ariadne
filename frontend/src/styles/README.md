# Frontend style system

Visual constitution source: `docs/plans/2026-07-22-frontend-aesthetic-audit.md`

## Files

- `tokens.css` — base design tokens (accent, radius, shadow, semantic colors)
- `themes.css` — light theme remaps (`cloud-blue`, `professional-pink`, `light-graphite`)
- `base.css` — document/window base
- `shared-shell.css` — shared shell frame, headers, toolbars, status strip, feedback, and common form primitives
- `views/*.css` — per-view stylesheets imported by their corresponding async view components (launcher, clipboard, capture-history, capture-overlay, media-inspect, ocr-overlay, hosts, workflows, json-compare, settings, api-testing, network-monitor, network-mini, pinned-image)

## Rules

1. Accent is brand primary only (scoped by active light theme in `themes.css`: `cloud-blue`, `professional-pink`, `light-graphite`).
2. No page-level second primary color dialect.
3. Radius: `--radius-sm|md|lg` only.
4. Shadow: `--shadow-soft|panel|float` only.
5. Prefer `Fancun*` components for ordinary controls.
6. User-visible copy stays product language, not design-doc English.
