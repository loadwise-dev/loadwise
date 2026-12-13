---
section: Fixed
---

- A baseline file with a malformed section (for example `findings` that is not a list, or an entry that is `null`) now stops with the "Baseline must be ..." message that names the file, instead of a raw TypeError.
- `--write-baseline` orders entries by code point instead of the machine's locale, so developers and CI write the same file for the same findings.
- Writing a baseline or report through a symbolic link whose target does not exist yet now creates the target and keeps the link, instead of replacing the link with a regular file.
- Checkstyle and GitLab reports now list an incomplete checker as a coverage entry on the project's manifest, and the GitLab report lists skipped files, so an incomplete run no longer reads as a clean pass.
- Large reports resolve each file's path once instead of once per finding, and recording many skipped files no longer slows down quadratically.
- `loadwise check --only rel` runs the source and contract checks side by side instead of one after the other.
- Checker child processes no longer receive `DATABASE_URL`; only `loadwise perf db` reads it.
