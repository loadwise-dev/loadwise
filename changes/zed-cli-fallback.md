---
section: Fixed
---

- If the declared project CLI is absent or a module is missing during its initial import, Zed tries the registered server. It looks for `loadwise` on `PATH` only when no server is registered. Rerun `npx loadwise editor setup --editor zed` to repair a stale registration.
- The launcher leaves later asynchronous startup failures to the CLI. It does not retry after language-server communication starts.
- On Windows, the fallback recognizes npm shims and pnpm's default `global/5` layout. For custom package stores and wrappers, register the server with `npx loadwise editor setup --editor zed` or configure `lsp.loadwise.binary.path` and its arguments.
