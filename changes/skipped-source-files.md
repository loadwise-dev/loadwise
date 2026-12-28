---
section: Fixed
---

- `check` scans JavaScript and TypeScript packages that have no `tsconfig.json` or `jsconfig.json`, at any depth below the scanned folder. Before, a project with only such packages could get no performance, reliability or security results.
- One broken `package.json` below the scanned folder no longer stops the scan. If it belongs to a workspace package, a note names the file.
- A checker that checks only some of the files says how many it left out and names one. `_coverage` lists it, like a skipped checker, as `incomplete` with reason `no-source-config`. Before, performance could check only the markup of a project without saying so.
- Text output names every skipped checker with the reason.
