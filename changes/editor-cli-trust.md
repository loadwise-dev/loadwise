---
section: Changed
---

Zed now requires explicit opt-in to run a project-local Loadwise CLI. For trusted projects, set `LOADWISE_USE_PROJECT_CLI` to `1` in `lsp.loadwise.binary.env`. Standalone reliability checks can read files up to 8 MiB when compacting inline image data leaves at most 1 MiB of source.
