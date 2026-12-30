---
section: Fixed
---

The engine build now rejects missing option values and conflicting choices before starting setup or writing a binary. For example, combining `--all` with a single `--out` path could overwrite earlier targets.
