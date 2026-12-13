---
section: Fixed
---

- Editor: a dismissed finding that repeats in a file stays dismissed while the file has unsaved edits, and dismissing it there sticks after the save.
- Editor: a new report from one checker no longer rebuilds every other checker's diagnostics, and each fix's paths are resolved once per report, so large projects stay responsive while saving. Hovers, code actions, completions, inlay hints and code lenses read only the findings of their own file.
- Editor: a `loadwise.cli` setting that names a missing file says so, and a checker that crashes shows its own error instead of "Unexpected end of JSON input".
- Editor: code lenses, and code actions requested without diagnostics, follow findings that unsaved edits moved, the way hovers and inlay hints already do.
- Editor: warnings the incremental watcher prints no longer end the "Scanning" progress before its first report, and each warning is logged as one line.
- Editor: creating a file no longer walks the whole workspace again to find the checkers it needs.
- Editor: "Manage Dismissed Findings" lists only the findings its buttons can restore on the current page.
- Editor: the first failed scan of a folder shows one notice per session, with a "Show Output" button in VS Code and VSCodium, instead of leaving the reason only in the output log.
- Editor: a generic `source.fixAll` code action on save, such as one set up for a linter, no longer applies Loadwise fixes; only `source.fixAll.loadwise` does.
