# Review of the expanded development labels

The 17 pinned projects and the five checker selections are unchanged. This review adds 341 examples to the 1,353 labels used for [0.12.2](0.12.2.md). The scorer measures 1,685 of 1,694 labels. Nine depend on coverage the partial scans cannot establish. The separate holdout does not contribute to these figures.

## Changes to the reviewed sample

- The first 307 additions cover performance, reliability, maintainability and accessibility cases. They include metadata reducers, collection bounds, error handling, generated code, form controls and keyboard interactions.
- A follow-up reviewed 28 sites across rules with little evidence. The available warning population was too small to reach ten default examples for most of these rules. For plaintext password storage and ORM Cartesian includes, the reviewed pins provided no further unlabelled default sites.
- Six more Documenso completion and rejection messages include a recipient token in a nested field and a wildcard destination. The original reports did not show those six as default warnings. They count as positive examples even on builds that miss them.
- One Directus verdict changed. The metadata reducer in api/src/services/meta.ts at line 37 can add a distinct enumerable property for every requested field, even when a value is undefined. The query sanitizer at api/src/utils/sanitize-query.ts lines 245–258 and the metadata tests at api/src/services/meta.test.ts lines 111–126 support retaining the warning.

## Comparison with the historical scorecard

The scorecard at b3416ddce used 1,131 labels. Relative to that version the new set adds 564 locations and retires one, with the Directus verdict change described above. The earlier Documenso location in packages/trpc/server/embedding-router/create-embedding-template.ts pointed to Promise.all at line 54. The Prisma operation is at line 56. The release reported the operation at that line. The old missing-positive entry and its replacement represent the same query.

Replaying the [release reports](0.12.2.md) on the original scorecard labels produced no regression. The same reports on the expanded sample give the following starting point for a matched comparison.

The table includes all 1,685 measured sites. A true negative is a reviewed negative example with no default warning. That includes cases available only as contextual advice. The 477 true negatives stay outside both precision and recall. Precision uses the 1,193 default warnings. Recall uses the 1,080 reviewed positives, including 15 misses.

| Checker         | True positives | False positives | Missed | True negatives | Measured | Precision |  Recall |
| --------------- | -------------: | --------------: | -----: | -------------: | -------: | --------: | ------: |
| Performance     |            312 |              55 |      3 |            253 |      623 |    85.01% |  99.05% |
| Reliability     |            181 |              31 |      3 |             63 |      278 |    85.38% |  98.37% |
| Maintainability |            272 |              11 |      0 |             16 |      299 |    96.11% | 100.00% |
| Security        |            169 |              20 |      9 |            136 |      334 |    89.42% |  94.94% |
| Accessibility   |            131 |              11 |      0 |              9 |      151 |    92.25% | 100.00% |

Reviewed sites include examples selected from checker output and targeted investigations. These results describe that sample. They cannot establish how many unlabelled defects a checker might miss.
