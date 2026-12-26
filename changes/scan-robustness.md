---
section: Fixed
---

- Files Git records as symbolic links are left out of every checker's file list, as links on disk already were. A Windows checkout with `core.symlinks=false` writes such a link as a small text file holding its target, which Loadwise used to parse and then report as an incomplete scan.
- A test or fixture file that does not parse, such as a deliberate syntax-error fixture or a file in a sample project under `tests/`, is still named in a note but no longer marks the checker incomplete. A source file outside test locations that does not parse still does.
- The maintainability checker no longer crashes on Windows when a `package.json` or other JSON config under the scanned folder is malformed. The same fix covers the other places that read JSON configs, such as `tsconfig.json`, `bun.lock` and `.vscode/tasks.json`.
- The "type libraries not installed" note prints once for each distinct set of libraries instead of once for every project of a monorepo.
- Files Git records as symbolic links are also left out of the tRPC contract file list and the unused-dismissal scan.
- When the parser for Python, Java, Go or another language fails, the note says so and no longer claims that your file does not parse. Output that breaks off while the parser runs is reported as a failure too.
