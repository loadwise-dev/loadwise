---
section: Removed
---

- The TypeScript scan engine, `--engine js`, `--engine native` and `--native`.
- The bundled `typescript` package and the optional `@typescript/typescript-*` compiler packages.
- The old `loadwise check` result cache, `LOADWISE_SCAN_CACHE_DEBUG` and the maintainability facts cache. With `LOADWISE_REPLAY=1`, `LOADWISE_SCAN_CACHE_MAX_ENTRIES` still limits how many results Loadwise keeps.
- Scanning on a platform without an engine package, such as FreeBSD or 32-bit ARM Linux, unless you build the engine from source and set `LOADWISE_ENGINE_BINARY`.
