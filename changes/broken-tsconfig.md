---
section: Changed
---

A `tsconfig.json` or `jsconfig.json` that is not valid JSON, cannot be read, extends a missing file or itself, or references a missing project no longer stops a checker (a config you name with `-p` still does when its base or reference is missing). Loadwise scans what it can, names the broken file in a note and in the report's skipped files, and exits with code 2.

A missing base inside any dot-folder of the project counts as not generated yet, as `.nuxt` does: the config is checked with its own settings, with a note.
