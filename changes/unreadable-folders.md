---
section: Fixed
---

A folder that Git or Loadwise cannot open is named in a note and in `skippedFiles`, and the check exits with code 2, instead of being left out silently. A checker that does not run because the project has no `tsconfig.json` or `jsconfig.json` has no report, so it names the folder only in the note and does not change the exit code.
