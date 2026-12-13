---
section: Fixed
---

- The scan cache no longer stores a report under the previous contents of a file that an editor, formatter or checkout rewrote while the cache key was being built, so restoring the file can no longer replay findings for the other version.
- The scan cache is bypassed when any ignored `loadwise.config.json` or `loadwise-baseline.json` cannot be fingerprinted, instead of stopping at that file and still caching the run.
- In `perf --watch` and the editor, a finding in an unchanged file is ranked again as a request or job path when another file starts or stops calling its function.
- Project-wide caller searches stay fast on large files written without semicolons, sibling-config sources are no longer parsed only to collect call names, and symbol reference lookups use each file's cached name index.
- On Windows, workspace discovery shares one Git listing when a path is typed with a lower-case drive letter or folder names in another case, instead of starting Git once per package.
