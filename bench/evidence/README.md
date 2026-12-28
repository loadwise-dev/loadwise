# Dedicated input benchmark

After building Loadwise, run `npm run bench:evidence` locally or add `-- --json` for per-case evidence. Run `node --test dist/test/shared/evidence-bench.test.js` to check the benchmark report format.

The benchmark runs the migration CLI on PostgreSQL SQL files, compares pairs of OpenAPI revisions with `rel contracts` in a temporary Git repository, and reads recorded PostgreSQL and MongoDB query plans. It compares each result with explicitly expected findings and checks that the clean controls produce zero findings. A missing finding or an unexpected finding makes the benchmark exit with status 1.

These offline fixtures measure specific regression cases. Migration checks parse SQL, and plan inspection reads saved counters. The report describes these fixture results. Corpus precision, recall, and database performance have their own benchmarks.
