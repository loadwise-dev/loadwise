---
section: Fixed
---

- Editor: `editor setup --no-extension` in a project without its own Loadwise install points the task at the per-user server install, as the native editor setups do, instead of a path in the npx cache. If that install fails, setup warns, names the path and suggests `npm i -D loadwise`.
