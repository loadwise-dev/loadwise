# Self-scan baseline audit

The self-scan config excludes tests, benchmarks, examples and installed packages. To audit the baseline, match the fingerprints with an unfiltered report from the same config, then check each export across production code, tests, scripts, benchmarks, integrations and documented package entry points.

The current `loadwise-baseline.json` retains one `large-module` finding for `lib/editor/standalone-performance-examples.ts`. That module is primarily a table with one entry per rule. The self-scan test requires complete checker reports and rejects stale suppressions.

## Previous audit

The previous baseline recorded 34 unused-export fingerprints with a combined count of 39. One fingerprint covers both `csharpCandidate` and `grammarGapCandidate`, which are consumed by the polyglot rules outside the self-scan scope.

The following exports had consumers in scopes the self-scan excludes. Paths in the second column are representative.

| Export                                                                       | Consumer                                                                  |
| ---------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| `applyChangesToText` in `lib/editor/apply-fix.ts`                            | `test/editor/apply-fix.test.ts`                                           |
| `analyzeArchitecture`                                                        | `test/maintainability/architecture/architecture.test.ts`                  |
| `applyAllChangesToText` in `lib/maintainability/cli/apply-fix.ts`            | `test/maintainability/cli/site-fix.test.ts`                               |
| `parseChangedRanges`                                                         | `test/shared/changed-lines.test.ts`                                       |
| `examples` in `lib/maintainability/examples.ts`                              | `test/maintainability/docs-sync.test.ts`                                  |
| `relativeName` in `lib/maintainability/project.ts`                           | `test/maintainability/architecture/data-access.test.ts`                   |
| `duplicateRule`                                                              | `test/maintainability/polyglot-duplicates.test.ts`                        |
| `testWriteContext`                                                           | `test/performance/analysis/review-context.test.ts`                        |
| `notifyEditor` from `lib/performance/cli/editor-signal.ts`                   | `test/performance/cli/editor-signal.test.ts`                              |
| `findingDetailLines`                                                         | `test/performance/site-fix-core.test.ts`                                  |
| `validateCommand`, `MongoRefusal`                                            | `test/performance/db-mongo.test.ts`                                       |
| `safeError`                                                                  | `test/performance/db-redact.test.ts`                                      |
| `validateParallelReads` from `lib/performance/query-loops/parallel-reads.ts` | `test/performance/query-loops/parallel-reads.test.ts`                     |
| `validateSnapshot`, `normalizeExpression`                                    | `test/performance/schema-model.test.ts`                                   |
| `parsePrismaSchema`                                                          | `test/performance/schema-prisma.test.ts`                                  |
| `buildFix`, `createFileCache` from `lib/performance/site-fix.ts`             | `test/performance/site-fix-core.test.ts`                                  |
| `byteOffsetToPosition`, `positionInTemplate`                                 | `test/performance/sql-parser.test.ts`                                     |
| `createAnalyzer` in `lib/security/analyze.ts`                                | `test/security/helpers.ts`                                                |
| `fixedRegexLiteral`                                                          | `test/security/round-f-f7.test.ts`                                        |
| `reviewedReason` from `lib/security/files/review-directive.ts`               | `test/security/files-scope.test.ts`                                       |
| `csharpCandidate`, `grammarGapCandidate`                                     | `polyglot/maintainability/rules.ts` registers them in the generated rules |
| `stats` in `lib/shared/analysis/scan-cache.ts`                               | `test/shared/analysis/scan-cache.test.ts`                                 |
| `ruleOptionSchemas`                                                          | `test/shared/config.test.ts`, `test/shared/docs-sync.test.ts`             |
| `parseConfigFile`                                                            | `test/shared/config-jsonc.test.ts`, `test/shared/fuzz-properties.test.ts` |
| `escapeData`, `escapeProperty`                                               | `test/shared/formats.test.ts`                                             |
| `resetCoverageNotes`                                                         | `test/shared/reporting/coverage-notes.test.ts`                            |
| `registeredRuleIds` from `lib/shared/reporting/pillars.ts`                   | `test/shared/explain.test.ts`                                             |
| `recommendedHeapMegabytes`, `userSetHeapLimit`                               | `test/shared/check-failures.test.ts`                                      |
| `parseSentryDsn`, `buildEnvelope` from `lib/shared/system/sentry.ts`         | `test/shared/sentry.test.ts`                                              |

`TypeScriptCheckerMatches` and `TypeScriptProgramMatches` in `lib/shared/types.ts` are compile-time assertions that keep the bundled TypeScript interfaces compatible with the shared adapters.

The other entries in that audit covered the control flow in `lib/performance/projects.ts`, the size of `lib/editor/language-server.ts` and `lib/editor/standalone-performance-examples.ts`, and the package entry point in `lib/shared/node-scan.ts`. The package manifest points to its compiled output, `dist/lib/shared/node-scan.js`. The project-discovery routine keeps config traversal, reference deduplication and diagnostic handling in one scope. The editor example module is primarily a table with one entry per rule.
