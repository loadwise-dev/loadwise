---
section: Removed
---

- The TypeScript scan engine, `--engine js`, `--engine native` and `--native`.
- The bundled `typescript` package and the optional `@typescript/typescript-*` compiler packages.
- The scan result cache of `loadwise check`, with `LOADWISE_SCAN_CACHE_DEBUG` and `LOADWISE_SCAN_CACHE_MAX_ENTRIES`, and the maintainability facts cache. Every scan reads the project again, unless you turn on `LOADWISE_REPLAY=1`.
- Scanning on a platform without an engine package, such as FreeBSD or 32-bit ARM Linux, unless you build the engine from source and set `LOADWISE_ENGINE_BINARY`.
