---
section: Changed
---

- `--changed-since <ref>` now compares with the merge base of the ref and HEAD, so lines a branch's base gained after it forked no longer count as changed. Without a shared history it compares with the ref and prints a note.
- A missing ref now suggests fetching it (and `fetch-depth: 0` in GitHub Actions), and a directory that does not exist is no longer reported as git missing.
