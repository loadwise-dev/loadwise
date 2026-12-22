---
section: Fixed
---

- Scans skip Yarn Plug'n'Play's generated `.pnp.cjs`, `.pnp.js` and `.pnp.loader.mjs`, as they already skip `.yarn/`, so they report no findings in files Yarn writes.
- The Go engine finds `@ast-grep/cli` under Yarn Plug'n'Play when Yarn unpacks its binary, as it does on Windows, instead of skipping the non-JavaScript maintainability checks.
