---
section: Fixed
---

- Editing a `loadwise.config.jsonc` now invalidates the scan cache, the same as editing a `loadwise.config.json`, so a changed JSONC config no longer replays a stale result.
- The editor integration recognises `loadwise.config.jsonc`: it watches the file for rescans, reads its `checkers` when the folder has no `loadwise.config.json`, and `loadwise editor doctor` reports it.
