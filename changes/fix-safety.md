---
section: Added
---

Every generated fix is now classified `safe` or `unsafe`. `loadwise fix --apply` applies only safe fixes, and the new `--unsafe-fixes` flag opts in to unsafe ones, still honoring `--only`, `--rule` and `--id`. A preview that leaves unsafe fixes behind ends with "N more fixes available with --unsafe-fixes". JSON output gains `fix.safety` and, for classified rules, `fix.safetyReason`; `requiresReview` stays and is true exactly for unsafe fixes. Rules whose fixes can change behavior without having been review-marked before, such as awaits reordered into `Promise.all`, added row limits, schema and index changes, per-item database and Redis lookups batched into one query matched by key in JavaScript, and security input handling, are now unsafe.
