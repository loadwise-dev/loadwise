---
section: Changed
---

The test runner now passes a 15-minute per-test timeout to `node --test`, so a hung test fails by name instead of stalling a CI shard until its job limit. Pass `--test-timeout` or set `LOADWISE_TEST_TIMEOUT_MS` to change it.
