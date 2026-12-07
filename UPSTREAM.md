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
- P5/P6: 8.2/niji 8 whitelist, HD, version-specific raw flag and niji 8 cref/cw guards. Offline parameter tests passed.
- P7: bounded byte decoding, strict equal dimensions, per-pixel nonzero RGB mask erasure, byte-only edit entrypoints. Browser-dependent tests have not run. Upstream editor still uses its v7 payload; version-specific channel editing needs completion before enabling capabilities.
- P8: no type invented or enabled; no upscale capability admitted.

## 3. Validation limits

No container was built or run locally. KasmVNC/Camoufox WM_CLASS behavior, read-only cache discovery, symlink venv and real sidecar isolation are unverified. The test stage currently checks Python Camoufox windows, not gomoufox sidecar ownership, and is insufficient for S1 completion. The gateway is not release-ready. The authoritative execution record is maintained in the design workspace's T3.1 change document.
