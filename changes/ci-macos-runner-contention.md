---
section: Fixed
---

Wait for `editor-package` to release its macOS runners before starting `macos` test shards in `check.yml`, and ensure `docs-only` PRs skip the Windows/Node 22 compatibility matrix even when they touch `.github/` template files.
