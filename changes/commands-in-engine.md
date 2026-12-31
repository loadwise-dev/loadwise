---
section: Changed
---

- Every command except `loadwise perf db` now runs in the Go engine: fixes, watch, the terminal interface, the agent commands and MCP server, the edit hook, editor setup and the language server. Node starts the engine and still serves the `scan()` API, the GitHub Action and `perf db`.
- The npm package has no required runtime dependencies any more. The PostgreSQL parser, YAML reader, CVSS scoring and language server are part of the engine.
