---
section: Added
---

`scripts/scaffold-rule` now accepts `--checker perf|rel|maint|sec|a11y` (default `maint`) and writes the registry entries, config schema ids, docs page stub and a test file for any checker; the performance, reliability, security and accessibility test files start with a failing placeholder test, while maintainability keeps its pending `test.todo` stubs; accessibility rules also get an empty entry in `lib/accessibility/wcag-criteria.ts`, with naming the WCAG criteria left as a manual step. Security rules also take `--cwe CWE-<number>` and get their CWE entry. The command prints the files it wrote and the manual steps that remain.
