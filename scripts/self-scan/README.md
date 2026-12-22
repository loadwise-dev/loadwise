# Self-scan baseline audit

The self-scan config excludes tests, benchmarks, examples, hooks, agent files, polyglot rules, schemas, engine tests and their data, vendored engine code (`engine/third_party/`) and installed packages. It scans the rest, which includes `bin/`, `lib/`, `scripts/` and `editor/`. To audit the baseline, match the fingerprints with an unfiltered report from the same config, then check each export across production code, tests, scripts, benchmarks, integrations and documented package entry points.

The current `loadwise-baseline.json` retains one `large-module` finding for `lib/editor/standalone-performance-examples.ts`. That module is primarily a table with one entry per rule. The self-scan test requires complete checker reports and rejects stale suppressions.
