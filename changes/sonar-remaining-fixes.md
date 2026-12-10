---
section: Fixed
---

Resolve remaining SonarCloud blocker and workflow least-privilege issues: make `visitShortCircuit` return `void` in `lib/security/route-action-auth.ts`, scope `ai-review-rotation.yml` `pull-requests` and `checks` permissions to the jobs that need them, and strip newlines from `ai-review-rotation.mjs` log lines.
