---
section: Changed
---

- `loadwise perf --watch`, `rel --watch` and `a11y --watch` run the same scan as the one-shot command in a new process after each change, so each report takes as long as a full scan of the programs, and the scan engine starts directly. A change to any file in the repository starts a scan, and edits inside `node_modules` or outside the repository no longer start one.
- The editor runs one `loadwise check` of the folder after each change and no longer keeps a watch process. It shows what a terminal check finds, including sources outside the project config. With a `loadwise.project` setting it runs one command per checker, all at once. With another `loadwise.cli` install, updates take longer.
- `loadwise check --watch` starts the scan engine directly, so each report arrives sooner.
