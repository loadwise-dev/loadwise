---
section: Fixed
---

`loadwise a11y` and `loadwise check --only a11y` no longer skip the frontend files of a project whose only `tsconfig.json` or `jsconfig.json` is in a sub-folder without frontend code. Running accessibility beside another checker already read them. One dynamic import in an example or test folder no longer hides every unused export and unreferenced file of the project.
