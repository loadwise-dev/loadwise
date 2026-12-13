---
section: Fixed
---

- GitLab and Checkstyle reports keep findings that have no file in the repository by attaching them to the project manifest, as SARIF and GitHub annotations do.
- GitHub annotations are limited to the highest-impact findings per level (GitHub drops the rest silently) and end with a notice counting the omitted ones, kept within the 10-notice limit.
- Markdown reports do not mention people or link issues from text taken from scanned code.
- The checker result schema declares `pillar`, `fixSelectionKey` and `related`, and requires 1-based finding positions.
