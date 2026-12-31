---
section: Fixed
---

- The online dependency check also reads the scope registries in pnpm's and npm's global settings and in `node_modules/.modules.yaml`, so packages of a private scope set only there are no longer sent by name.
- `loadwise agent init --hook` no longer edits a pre-commit hook written in Python, Node or another language, which broke every commit. It prints the command to add instead.
