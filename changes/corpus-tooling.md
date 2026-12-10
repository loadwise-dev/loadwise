---
section: Changed
---

- `npm run bench:corpus -- --rules <ids>` scores only the named rules, scanning just the repositories with labels for them and only their checkers.
- `npm run bench:corpus -- --heavy-concurrency <n>` runs the four largest corpus repositories `n` at a time alongside the others, slowest first, instead of one at a time after them. The default is unchanged.
- `--write-scores` records completed scan times from full-corpus runs. Later runs with the same scheduling print `SLOWER` when a comparable scan takes well over its recorded time.
- `npm run bench:scorecard` accepts scores written with `--allow-partial`. Labels for units the run left out no longer count as stale, and `--write-scores --from <dir>` keeps the recorded scan times.
