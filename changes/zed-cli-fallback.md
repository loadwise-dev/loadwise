---
section: Fixed
---

- When the declared project CLI or one of its startup imports is missing, Zed tries the registered server or a `loadwise` executable on `PATH`. If neither is available, it explains how to install the server. Other launch failures include the underlying error.
- On Windows, the fallback recognizes npm shims and pnpm's default `global/5` layout. For custom package stores and wrappers, register the server with `npx loadwise editor setup --editor zed` or configure `lsp.loadwise.binary.path` and its arguments.
