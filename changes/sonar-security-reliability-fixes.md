---
section: Fixed
---

Resolve high-impact SonarCloud security and reliability findings: replace the exponential regex in `workspaceGlobs` with a linear line scan, upgrade internal scan-cache fingerprints from SHA-1 to SHA-256, remove default object literal parameters in middleware and XSS helpers, remove a non-interactive `tabIndex` in `StepViewer`, and clean up comment text in `secrets.ts`.
