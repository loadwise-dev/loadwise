---
section: Fixed
---

- The type check before a fix is written refuses an edit that removes an export another file still imports, and names the importing file. When the type check cannot run for a file, or cannot look at every importing file of a very large project, one note says why, and it names only files that were actually changed.
- A reversal that is refused because files changed lists every changed file.
- Fix previews say that applying also formats the edited lines (unless `--no-format`), applied runs say how to make a later run undoable with `--record-reversal`, `--staged` runs say the fixes must be staged with `git add`, and leftover `.loadwise-*.tmp` files from an interrupted run are listed before applying.
