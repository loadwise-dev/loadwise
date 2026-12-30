---
section: Fixed
---

The test runner now rejects mixed `--ci-shard` and `--test-shard` options that could silently skip suites. Compiled-only checkouts fail when no tests exist before sharding, while a valid empty shard still succeeds.
