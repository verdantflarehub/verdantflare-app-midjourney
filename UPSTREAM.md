# Upstream provenance and patch status

## 1. Baseline

- Source: `ehmo/mj`, supplied audit baseline `e8dbe16` (`v0.11.1`).
- Module path remains `github.com/ehmo/mj`; original MIT license retained.
- Source imported from the approved audit copy; no upstream fetch or Git commit performed.

## 2. Local patches

- P1: `serve --headful/--proxy`, DISPLAY guard, configuration and `MJ_PROXY` override.
- P2: append `Config.LaunchOptions` after upstream defaults; slot-specific profile, venv and window arguments in the browser adapter. Real gomoufox dual-slot launch remains unverified.
- P3: serialize page checks, repair and operations; closed/cross-origin pages are replaced without retrying business requests. Rebuild counter exposed. Dependency-blocked tests have not run.
- P4: gateway packages and dual listeners are partial implementation. The executable keeps admission closed: catalog, browser workers and lifecycle integration are not complete.
- P5/P6: 8.2/9/niji 8 whitelist, HD, V9 thinking flag, version-specific raw flag and niji 8 cref/cw guards. Offline parameter tests passed.
- P7: bounded byte decoding, strict equal dimensions, per-pixel nonzero RGB mask erasure, byte-only edit entrypoints. Browser-dependent tests have not run. Upstream editor still uses its v7 payload; version-specific channel editing needs completion before enabling capabilities.
- P8: no type invented or enabled; no upscale capability admitted.

## 3. Verified CI runtime facts

- Real Linux GTK3 Camoufox (`camoufox==0.4.11`, `playwright==1.57.0`) `WM_CLASS` measured via `xprop -id <wid> WM_CLASS` in GitHub Actions `test` stage (run `47891132350`):
  - `WM_CLASS(STRING) = "Navigator", "mj-acct_00000001"`
  - `WM_CLASS(STRING) = "Navigator", "mj-default"`
  - `res_name` is fixed to `"Navigator"` by Firefox/Camoufox GTK3; `res_class` is strictly controlled by `--class mj-<account_id>`. `runtime/desktop-focus.sh` matches `inst == "Navigator" && cls == "mj-<account_id>"`.
- Pre-fetched Camoufox cache at `/opt/camoufox/cache/camoufox` is symlinked to `/home/app/.cache/camoufox` so non-root UID 1000 processes use the baked-in binary with zero runtime download while keeping `XDG_CACHE_HOME=/home/app/.cache` writable.
