---
section: Changed
---

- `perf`, `rel`, `maint`, `sec` and `a11y` `--fix --yes` no longer edit a doubtful finding, also with `--all-findings`: one in a test source, on a reviewed line, with a saved verdict, or with another reason in its code to doubt it, such as a script or a browser file, as `loadwise fix` already holds them. Such a fix counts as needing individual review; apply it with `--fix --only <id>` or approve it in `--fix`.
