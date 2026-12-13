---
section: Changed
---

- Unknown rule ids (in `loadwise.config.json` or `--ignore`), unknown config keys and unknown per-rule option names suggest the nearest valid name.
- A syntax error in `loadwise.config.json` reports its line and column, as `.jsonc` files do.
- `--workspace` accepts an unscoped name such as `web` for `@org/web` when only one package matches, and a selector that matches nothing lists the available workspace names and suggests the nearest one.
