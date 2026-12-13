---
section: Fixed
---

- Editor: the VS Code extension uses a project's Loadwise install when it needs the same Node version as the bundled server, as on editors that ship Node 22 below 22.24.
- Editor: Tab autofix waits for typing and cursor moves to settle before it asks the code action providers about the line, and ignores changes to other documents.
- Editor: after the language server fails to start, opening or creating files no longer retries it; a trust, folder or setting change or the Rescan command still does.
- The editor accepts project Loadwise installations from 0.6.0 up to the bundled server's minor version without a per-release list, and writes to its log which CLI it chose and why a project CLI was ignored.
