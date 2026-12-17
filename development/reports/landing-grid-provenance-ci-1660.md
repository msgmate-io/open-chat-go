# Landing simulation grid: panel, health and provenance metadata (ci#1660)

The landing grid at `/evaluations_and_benchmarks` (and the clips linked from
`/any_use_case`) was a flat list of tiles. From a tile alone it was not obvious

- whether it is a single-actor or a two-app (side-by-side) recording,
- which app is on which panel (Open-Chat vs Forgejo),
- which provider/model/run/image recorded it and when it was last refreshed,
- whether a clip is stale or degraded (for example a frozen frame).

`development/scripts/landing_grid_provenance.py` adds the missing metadata to
the published grid manifest (`landing_grid_manifest.py` output) without touching
the asset-naming contract, and documents the render contract the landing
frontend consumes.

## Usage

```bash
python3 development/scripts/landing_grid_provenance.py \
  development/reports/landing-grid-manifest-ci-1656.json \
  --provenance development/reports/recording-provenance.json \
  --out development/reports/landing-grid-provenance-ci-1660.json
```

`--provenance` is an optional sidecar (`{"recordings": [...]}` or a bare list)
whose records carry `scenarios`, `run_id`, `recorded_at`, `provider`, `model`,
`image`, `duration_seconds`, `themes` and an optional `degraded` flag/reason.
`--missing-asset <path>` marks an asset that is not present in the published
bundle.

## Manifest schema (additive; every unknown key passes through)

Per `tiles[]` / `stills[]` / `pairs[]` entry:

| field | meaning |
| --- | --- |
| `panels[]` | ordered layout. `{side: left\|right\|single, label, width, actions}`. A single-actor recording has exactly one `side: "single"` panel with `label: null` and `width: 1`, so the tile layout is unchanged. A two-app recording has `left` (`Open-Chat`) and `right` (`Forgejo`), `width: 0.5` each. |
| `two_app` | `true` for a side-by-side recording. |
| `health` | `{state: ok\|degraded\|missing, degraded, reasons[], hide_media, usable}`. `hide_media` is `true` for a missing asset, so the grid never renders a broken/empty placeholder; `degraded` is rendered but marked and dimmed. |
| `provenance` | `{available, scenario, run_id?, recorded_at?, provider?, model?, image?, duration_seconds?, themes?}`. Only keys the manifest actually knows are emitted; a tile with no provenance reports `available: false` instead of invented defaults. |

For a two-app recording the tile `description` is rewritten to name each app and
its actions ("Two apps side by side: Open-Chat on the left shows ..., Forgejo on
the right shows ..."). Single-actor descriptions are left untouched.

The manifest also gains a `summary` block (`tiles`, `two_app`, `degraded`,
`missing`) so the audit report and CI logs can show grid health at a glance.

## Render contract (landing frontend)

`clients/integrations/product_landing_pages/frontend/components/simulations/SimulationTileMeta.tsx`
(the landing repo,
`msgmate-io/open-chat-go-product-landing-pages`) implements this half:

- `SimulationTileFrame` - single-actor: child rendered unchanged; two-app: a
  two-column grid (`panels[].width`) with one labelled panel per app; missing:
  no media at all, only a "recording missing" marker; degraded: media rendered
  with reduced opacity/saturation plus the reason.
- `SimulationPanelLabels` - one uppercase label per panel (`Open-Chat`,
  `Forgejo`), with the panel `actions` in the tooltip. No label for single tiles.
- `SimulationTileMetaBar` - one quiet caption line with `run <id>`,
  `recorded_at` (UTC, locale-independent), `provider/model`, duration and theme
  variants, plus a `two-app` badge and the degraded/missing badge. Renders
  nothing when a healthy tile has no provenance, so tiles stay uncluttered.
- `simulationTileMeta()` - reads `panels`/`two_app`/`health`/`provenance` from a
  manifest entry, defaulting to the single-panel, healthy, no-provenance case so
  tiles from an older manifest keep working.

All chrome uses `currentColor` and translucent greys, so the same markup is
legible in the dark and the light theme without theme-specific tokens.

## Verification

`development/scripts/tests/test_landing_grid_provenance.py` is hermetic (inline
fixtures, no video tooling, no network) and covers the panel layout, the
description rewrite, the health states (ok/degraded/missing), the provenance
key filtering, pass-through of unknown manifest keys and determinism.
