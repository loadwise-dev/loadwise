---
section: Fixed
---

- When git refuses to read a repository, for example because another user owns the folder in a container, `rel contracts` and `rel migrations` with `--changed-since` repeat its reason instead of saying there is no git repository.
