---
section: Changed
---

Every generated fix is now classified `safe` or `unsafe`, and `loadwise fix --apply` applies only safe fixes. The new `--unsafe-fixes` flag also applies unsafe ones, still honoring `--only`, `--rule` and `--id`. A preview that leaves unsafe fixes behind ends with "N more fixes available with --unsafe-fixes". JSON output gains `fix.safety` and, for classified rules, `fix.safetyReason`; `requiresReview` stays and is true exactly for unsafe fixes.

More fixes now need a review, because they can change behavior: awaits reordered into `Promise.all`, added row limits, schema and index changes, database and Redis lookups batched into one query, security input handling, synchronous file, compression, crypto or password-hashing calls replaced with `await`, a repeated `find` cached in a `Map`, a lookup moved out of a loop, and an added HTTP timeout.
