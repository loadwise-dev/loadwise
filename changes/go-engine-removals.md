---
section: Removed
---

- The TypeScript scan engine, `--engine js`, `--engine native` and `--native`.
- The bundled `typescript` package and the optional `@typescript/typescript-*` compiler packages.
- The scan result cache of `loadwise check`, with `LOADWISE_SCAN_CACHE_DEBUG` and `LOADWISE_SCAN_CACHE_MAX_ENTRIES`, and the maintainability facts cache. Every scan reads the project again.
