---
section: Security
---

The GitHub Action now installs its runtime with `npm ci --ignore-scripts`, so a first run on each runner no longer executes dependency install scripts or the repository's own `prepare` hook in your workflow.
