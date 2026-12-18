---
section: Changed
---

- `--all-findings` shows the lower-confidence findings that are hidden by default. It is the new name of `--include-contextual`, which keeps working as an alias. Text output lists these findings after the default ones under a "Needs review (lower confidence)" heading, and the hidden-count line now says how to show them (and, for the five checkers, that `loadwise agent triage` can check them). JSON output is unchanged.
