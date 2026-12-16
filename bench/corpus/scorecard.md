# Rule scorecard

## Corpus coverage & legend

Manifest repositories: 17

| Checker | Scanned | Skipped / Not Scanned |
| ------- | ------: | --------------------- |
| perf    |   17/17 | none                  |
| rel     |   17/17 | none                  |
| maint   |   17/17 | none                  |
| sec     |   17/17 | none                  |
| a11y    |   17/17 | none                  |

Scanned counts include partial runs. Findings and labels in the skipped files are outside the scores.

- juice-shop.maint skipped 39 files. Cross-file rules are unmeasured.
- juice-shop.rel skipped 39 files.
- medusa.maint skipped 22 files. Cross-file rules are unmeasured.

- **TP / FP / Missed**: reviewed true positives, reviewed false positives, and known misses recorded in the saved `bench/corpus/scores.json` snapshot. The ratios are **Precision** (`TP / (TP + FP)`) and **Recall** (`TP / (TP + Missed)`). Unreviewed findings and unknown misses are outside these denominators.
- **Precision (n) / Recall (n)** show the active sample sizes. The adjacent columns use exact one-sided 95% binomial lower bounds, displayed as whole percentages. The selected examples help compare results on this corpus. Population-level confidence would require independent, representative sampling.
- **Labels**: hand-labelled examples covered by this snapshot, including historical FPs that have since been fixed.
- **Status**: `measured` means at least 10 labels and a 95% lower bound for precision at or above the 80% floor before rounding.
- `provisional` means at least 10 labels with either a lower bound below the floor or no labelled TP or FP to estimate precision.
- `thin` means 1-9 labels, and `unmeasured` means no labels.
- `not-scanned` means the checker did not run in `scores.json`.

## perf

135 rules: 3 measured, 20 provisional, 30 thin, 82 unmeasured

Pooled labelled precision: 95% (332), 95% lower bound 92%

| Rule                                 | Impact   |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status      |
| ------------------------------------ | -------- | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ----------- |
| angular-default-change-detection     | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| angular-missing-cleanup              | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| angular-ngfor-missing-trackby        | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| angular-route-missing-title          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| angular-subscribe-without-cleanup    | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| angular-template-method-call         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| angular-track-by-index               | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| array-shift-in-fifo-drain            | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| count-then-page-serial               | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| db-duplicate-index                   | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| db-missing-index                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| db-seq-scan-heavy-table              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| db-slow-query-plan                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| db-sqlite-large-scan                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| db-unindexed-foreign-key             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| db-unused-index                      | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| dom-listener-without-cleanup         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| drizzle-last-insert-id               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| drizzle-query-in-loop                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| express-missing-compression          | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| external-call-in-transaction         | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| heavy-media-in-request-handler       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| js-fixed-regexp-in-loop              | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| known-reads-awaited-serially         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| list-count-per-request               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| lit-missing-cleanup                  | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| llm-call-without-max-tokens          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| mikroorm-missing-identity-map-bypass | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mongo-collection-scan-observed       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mongoose-hydrate-for-to-object       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| next-client-fetched-page-content     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| next-server-fetch-waterfall          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| next-sitewide-noindex                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| notification-send-in-loop            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| nuxt-client-fetched-page-content     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| nuxt-fetch-waterfall                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| nuxt-missing-route-metadata          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| nuxt-sitewide-noindex                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-count-for-existence              | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-filter-materialization           | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-first-materialization            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-load-then-save                   | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-top-k-materialization            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-transaction-in-loop              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-unused-count                     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| password-hash-pure-js                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| pg-count-materialization             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| pg-filter-materialization            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| pg-first-materialization             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| pg-query-in-loop                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| pg-top-k-materialization             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| pg-unreleased-checkout               | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| pool-created-per-request-or-item     | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-count-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-filter-materialization        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-first-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-top-k-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-wide-projection               | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| promise-combinator-serial-await      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| queue-add-in-loop                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| react-index-as-key                   | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| react-inline-object-in-jsx-prop      | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| react-missing-cleanup                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| react-unthrottled-input-fetch        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| rebuild-lookup-in-loop               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| redis-command-in-loop                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| redis-keys-command                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| repeated-workbook-decode             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| solid-missing-cleanup                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| sql-select-star-in-query             | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| svelte-client-fetched-page-content   | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| svelte-each-missing-key              | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| svelte-index-as-key                  | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| svelte-load-fetch-waterfall          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| svelte-missing-cleanup               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| svelte-missing-route-metadata        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| typeorm-existence-materialization    | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| typeorm-load-then-save               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| typeorm-transaction-in-loop          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| typeorm-unused-count                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| typeorm-wide-projection              | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| vue-v-if-with-v-for                  | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-cartesian-include                | high     |   0 |   2 |      0 |      3 |        0% (2) |                  0% |          - |                - | yes | thin        |
| unbounded-module-cache               | medium   |   3 |   4 |      0 |     18 |       43% (7) |                 13% |   100% (3) |              37% | no  | provisional |
| node-event-listener-leak             | high     |   3 |   3 |      0 |     20 |       50% (6) |                 15% |   100% (3) |              37% | no  | provisional |
| orm-deep-offset                      | high     |   4 |   2 |      0 |      7 |       67% (6) |                 27% |   100% (4) |              47% | no  | thin        |
| loop-copy-accumulator                | medium   |   5 |   1 |      0 |     10 |       83% (6) |                 42% |   100% (5) |              55% | yes | provisional |
| reduce-copy-accumulator              | medium   |  49 |   5 |      0 |    145 |      91% (54) |                 82% |  100% (49) |              94% | yes | measured    |
| array-repeated-find                  | medium   |  27 |   1 |      0 |     41 |      96% (28) |                 84% |  100% (27) |              89% | yes | measured    |
| array-repeated-membership            | medium   |   5 |   0 |      0 |     10 |      100% (5) |                 55% |   100% (5) |              55% | yes | provisional |
| dom-layout-thrashing                 | medium   |   1 |   0 |      0 |      2 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| dom-unthrottled-scroll-resize        | low      |   2 |   0 |      0 |      8 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| filter-for-existence                 | low      |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| frontend-barrel-heavy-import         | low      |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin        |
| frontend-navigation-without-link     | low      |   3 |   0 |      0 |      5 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| frontend-render-blocking-script      | medium   |   3 |   0 |      0 |      6 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| graphql-n-plus-one-resolver          | high     |   4 |   0 |      0 |     13 |      100% (4) |                 47% |   100% (4) |              47% | no  | provisional |
| guard-query-per-request              | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| index-missing-filter                 | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| index-missing-foreign-key            | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| index-missing-order                  | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| index-redundant-prefix               | low      |   7 |   0 |      0 |     10 |      100% (7) |                 65% |   100% (7) |              65% | yes | provisional |
| index-unusable-expression            | high     |   5 |   0 |      0 |      5 |      100% (5) |                 55% |   100% (5) |              55% | yes | thin        |
| index-unusable-pattern               | high     |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| json-roundtrip-clone                 | low      |   1 |   0 |      0 |     10 |      100% (1) |                  5% |   100% (1) |               5% | yes | provisional |
| json-stringify-in-loop               | medium   |   2 |   0 |      0 |     31 |      100% (2) |                 22% |   100% (2) |              22% | no  | provisional |
| list-query-overfetch                 | medium   |   8 |   0 |      0 |     11 |      100% (8) |                 69% |   100% (8) |              69% | yes | provisional |
| mongoose-missing-lean                | medium   |  13 |   0 |      0 |     22 |     100% (13) |                 79% |  100% (13) |              79% | no  | provisional |
| next-missing-route-metadata          | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| node-sync-compression-in-async       | medium   |   2 |   0 |      0 |      3 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| node-sync-crypto-in-async            | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| node-sync-fs-in-async                | medium   |  13 |   0 |      0 |     44 |     100% (13) |                 79% |  100% (13) |              79% | yes | provisional |
| orm-query-in-loop                    | high     |   8 |   0 |      1 |     11 |      100% (8) |                 69% |    89% (9) |              57% | yes | provisional |
| password-hash-sync-in-async          | high     |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| prisma-count-for-existence           | medium   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| prisma-distinct-in-memory            | medium   |   8 |   0 |      0 |      8 |      100% (8) |                 69% |   100% (8) |              69% | yes | thin        |
| prisma-query-in-loop                 | high     |  10 |   0 |      0 |     12 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| prisma-relation-count-in-list        | medium   |   4 |   0 |      0 |      4 |      100% (4) |                 47% |   100% (4) |              47% | yes | thin        |
| react-component-defined-in-component | medium   |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | no  | provisional |
| react-context-value-recreated        | low      |  35 |   0 |      0 |     35 |     100% (35) |                 92% |  100% (35) |              92% | no  | measured    |
| react-fetch-in-effect-no-abort       | low      |   2 |   0 |      0 |      4 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| sequelize-missing-raw                | medium   |   4 |   0 |      0 |      4 |      100% (4) |                 47% |   100% (4) |              47% | no  | thin        |
| serial-awaits-in-literal             | medium   |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | yes | provisional |
| service-query-in-loop                | high     |   9 |   0 |      0 |     13 |      100% (9) |                 72% |   100% (9) |              72% | yes | provisional |
| session-memory-store                 | high     |   1 |   0 |      0 |      2 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| unbounded-list-query                 | high     |   6 |   0 |      0 |      9 |      100% (6) |                 61% |   100% (6) |              61% | yes | thin        |
| vue-index-as-key                     | low      |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin        |
| vue-v-for-missing-key                | low      |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| vue-watch-missing-cleanup            | medium   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin        |
| await-before-early-exit              | medium   |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin        |
| node-sync-process-in-async           | high     |   0 |   0 |      0 |     11 |             - |                   - |          - |                - | yes | provisional |
| numeric-sort-for-extreme             | low      |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin        |
| orm-count-materialization            | medium   |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin        |
| sequential-http-in-loop              | high     |   0 |   0 |      0 |      4 |             - |                   - |          - |                - | yes | thin        |
| whole-payload-in-memory              | medium   |   0 |   0 |      0 |      8 |             - |                   - |          - |                - | no  | thin        |

## rel

121 rules: 1 measured, 15 provisional, 12 thin, 93 unmeasured

Pooled labelled precision: 95% (193), 95% lower bound 92%

| Rule                                  | Impact   |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status      |
| ------------------------------------- | -------- | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ----------- |
| angular-async-effect-callback         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| angular-signal-mutated-in-place       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| api-enum-value-removed                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| api-removed-field                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| api-removed-operation                 | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| api-required-input                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| api-type-changed                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| assignment-in-condition               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| async-route-unhandled-rejection       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| browser-not-closed                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| check-then-update-race                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| crlf-unsafe-line-split                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| csharp-async-void                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| csharp-disposable-without-using       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| csharp-sync-task-wait-in-async        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| db-pool-client-not-released           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| discarded-error-result                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| discarded-file-write-count            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| drizzle-unfiltered-write              | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| drizzle-write-preflight               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| expo-env-missing-prefix               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| go-defer-before-error-check           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| go-error-discarded                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| go-http-call-without-deadline         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| go-http-response-body-not-closed      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| go-sql-rows-leaked                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| go-sql-rows-unchecked-err             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| invalid-typeof-comparison             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| java-resource-without-try             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| java-shared-date-format               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| kotlin-run-blocking-in-suspend        | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| lit-state-mutated-in-place            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| loop-index-past-length                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| lossy-same-file-text-rewrite          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| migration-breaking-drop               | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-breaking-rename             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-column-type-rewrite         | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-concurrent-in-transaction   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-constraint-not-valid        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-constraint-without-index    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-index-not-concurrent        | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-missing-lock-timeout        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-mysql-lock-unspecified      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-mysql-table-copy            | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-not-null-without-default    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-set-not-null-scan           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-sqlserver-offline-index     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| migration-table-access-exclusive-lock | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| migration-table-rewrite-command       | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| migration-unparsed                    | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| migration-volatile-default            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| mongodb-uncast-id                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mongoose-aggregate-uncast-id          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mysql-last-insert-id-on-pool          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mysql-session-on-pool                 | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| nan-comparison                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| next-server-env-in-client             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| numeric-array-default-sort            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| orm-transaction-client-escape         | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| payment-missing-idempotency-key       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| pg-advisory-lock-session              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| pg-listen-session                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| pg-transaction-on-pool                | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| pool-without-connection-timeout       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-dependent-writes               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-read-modify-write              | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-transaction-client-escape      | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| python-bare-except                    | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| python-file-not-closed                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| python-mutated-mutable-default        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| python-requests-without-timeout       | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| python-swallowed-exception            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| query-runner-not-released             | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| react-async-effect-callback           | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| react-effect-sets-state-every-render  | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| react-state-mutated-in-place          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| redis-incr-then-expire                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| return-in-finally                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| return-newline                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| rust-blocking-std-in-async            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| rust-mutex-guard-across-await         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| rust-unwrap-in-production             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| same-file-stream-truncation           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| solid-async-effect-callback           | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| solid-effect-writes-read-signal       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| solid-signal-mutated-in-place         | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| sql-insert-truncated-at-semicolon     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| svelte-async-effect-callback          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| test-cleanup-after-await              | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| typeorm-transaction-client-escape     | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| upload-without-size-limit             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| vite-env-missing-prefix               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| webhook-missing-idempotency-check     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| async-promise-executor                | high     |   6 |   3 |      0 |     15 |       67% (9) |                 34% |   100% (6) |              61% | no  | provisional |
| unbounded-promise-all                 | high     |  22 |   3 |      0 |     33 |      88% (25) |                 72% |  100% (22) |              87% | no  | provisional |
| async-callback-unhandled-rejection    | high     |   8 |   1 |      0 |     11 |       89% (9) |                 57% |   100% (8) |              69% | yes | provisional |
| unguarded-boundary-access             | medium   |   8 |   1 |      0 |     12 |       89% (9) |                 57% |   100% (8) |              69% | yes | provisional |
| floating-promise                      | high     |  11 |   1 |      0 |     15 |      92% (12) |                 66% |  100% (11) |              76% | yes | provisional |
| async-array-predicate                 | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| child-process-without-error-listener  | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | provisional |
| error-logged-without-stack            | low      |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | no  | provisional |
| error-rethrown-without-cause          | low      |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| file-handle-not-closed                | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| find-then-create-race                 | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | provisional |
| http-call-without-timeout             | high     |  32 |   0 |      0 |     41 |     100% (32) |                 91% |  100% (32) |              91% | yes | measured    |
| json-parse-unguarded                  | medium   |   4 |   0 |      0 |     10 |      100% (4) |                 47% |   100% (4) |              47% | yes | provisional |
| parse-failure-resets-file             | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| promise-return-escapes-catch          | high     |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | yes | provisional |
| react-list-missing-key                | medium   |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | provisional |
| request-number-unvalidated            | medium   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| retry-without-backoff                 | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| stream-pipe-unhandled-error           | high     |   4 |   0 |      0 |     10 |      100% (4) |                 47% |   100% (4) |              47% | yes | provisional |
| swallowed-error                       | medium   |  11 |   0 |      0 |     35 |     100% (11) |                 76% |  100% (11) |              76% | no  | provisional |
| switch-not-exhaustive                 | medium   |   2 |   0 |      0 |     10 |      100% (2) |                 22% |   100% (2) |              22% | no  | provisional |
| throw-non-error                       | medium   |   6 |   0 |      0 |      9 |      100% (6) |                 61% |   100% (6) |              61% | yes | thin        |
| uncaught-exception-continues          | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| unchecked-json-cast                   | medium   |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| unreachable-code                      | medium   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| interval-not-cleared                  | medium   |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | no  | thin        |
| orm-unfiltered-write                  | critical |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | no  | thin        |
| vue-async-effect-callback             | medium   |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin        |

## maint

31 rules: 6 measured, 10 provisional, 8 thin, 7 unmeasured

Pooled labelled precision: 99% (274), 95% lower bound 98%

| Rule                          | Impact |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status      |
| ----------------------------- | ------ | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ----------- |
| data-access-boundary          | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| file-placement                | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| folder-boundary               | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| python-interactive-debugger   | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| query-mutates-state           | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| redundant-promise-wrapper     | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| unused-dependency             | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| large-class                   | low    |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | no  | provisional |
| unused-export                 | low    |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | yes | provisional |
| arguments-object              | low    |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| deep-control-flow             | low    |  28 |   0 |      0 |     30 |     100% (28) |                 90% |  100% (28) |              90% | yes | measured    |
| dependency-cycle              | high   |   9 |   0 |      0 |      9 |      100% (9) |                 72% |   100% (9) |              72% | yes | thin        |
| deprecated-node-api           | medium |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| double-type-assertion         | low    |  29 |   0 |      0 |     30 |     100% (29) |                 90% |  100% (29) |              90% | no  | measured    |
| duplicate-implementation      | medium |  28 |   0 |      0 |     29 |     100% (28) |                 90% |  100% (28) |              90% | yes | measured    |
| explicit-any                  | low    |  22 |   0 |      0 |     23 |     100% (22) |                 87% |  100% (22) |              87% | no  | measured    |
| focused-test-committed        | medium |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| high-branch-complexity        | medium |  28 |   0 |      0 |     30 |     100% (28) |                 90% |  100% (28) |              90% | yes | measured    |
| large-module                  | low    |  27 |   0 |      0 |     30 |     100% (27) |                 89% |  100% (27) |              89% | yes | measured    |
| long-parameter-list           | low    |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | yes | provisional |
| node-callback-api             | low    |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| stray-console                 | low    |   6 |   0 |      0 |     10 |      100% (6) |                 61% |   100% (6) |              61% | yes | provisional |
| then-chain-in-async           | low    |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| ts-suppression-without-reason | low    |   8 |   0 |      0 |     10 |      100% (8) |                 69% |   100% (8) |              69% | no  | provisional |
| tsconfig-strict-disabled      | medium |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | no  | provisional |
| unreferenced-file             | low    |   5 |   0 |      0 |     10 |      100% (5) |                 55% |   100% (5) |              55% | no  | provisional |
| unsafe-wide-type              | low    |   2 |   0 |      0 |      3 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin        |
| unused-import                 | low    |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| unused-local-function         | low    |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin        |
| unused-local-variable         | low    |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| var-declaration               | low    |   1 |   0 |      0 |      2 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |

## sec

131 rules: 1 measured, 17 provisional, 32 thin, 81 unmeasured

Pooled labelled precision: 93% (189), 95% lower bound 89%

| Rule                                           | Impact   |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status      |
| ---------------------------------------------- | -------- | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ----------- |
| angular-bypass-security-trust                  | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| azure-pipelines-script-injection               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| bcrypt-low-cost                                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| bitbucket-pipelines-script-injection           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| bitbucket-pipelines-unpinned-image             | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| circleci-script-injection                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| circleci-unpinned-image                        | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| circleci-unpinned-orb                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| client-env-secret-exposed                      | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| command-injection                              | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| config-cors-credentials-any-origin             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| config-unsafe-security-header                  | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| csharp-binaryformatter-request-deserialization | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| dependency-known-vulnerability                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| discarded-signature-verification-result        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| dockerfile-add-remote-url                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| dom-xss-sink                                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| drizzle-scope-unverified                       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| drizzle-sql-raw-dynamic                        | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| express-missing-helmet                         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| github-actions-pull-request-target-checkout    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| gitlab-ci-script-injection                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| gitlab-ci-unpinned-image                       | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| gitlab-ci-unpinned-include                     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| graphql-batching-unbounded                     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| graphql-introspection-enabled                  | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| graphql-query-depth-unbounded                  | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| hosting-redirect-external-wildcard             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| insecure-deserialization                       | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| java-des-cipher                                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| java-objectinputstream-request-deserialization | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| jenkinsfile-credential-interpolation           | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| jenkinsfile-script-injection                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| js-yaml-unsafe-schema                          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| jsx-javascript-url                             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| jwt-none-algorithm                             | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| jwt-weak-secret-literal                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| knex-scope-unverified                          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| kubernetes-privileged-container                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| kysely-scope-unverified                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| kysely-sql-raw-dynamic                         | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| ldap-filter-injection                          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mass-assignment                                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mikro-orm-dynamic-query-text                   | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mikro-orm-scope-unverified                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mongodb-scope-unverified                       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mongoose-scope-unverified                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| mysql-dynamic-query-text                       | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| mysql-object-placeholder-injection             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| next-image-any-remote-host                     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| nginx-proxy-pass-request-host                  | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| package-script-remote-code                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| password-hash-in-response                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| pg-dynamic-query-text                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| prisma-operator-injection                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| prisma-scope-unverified                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| raw-content-disposition-filename               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| react-dangerously-set-inner-html               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| reflected-xss-response                         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| regex-from-input                               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| request-selected-executable                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| sequelize-scope-unverified                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| sqlite-dynamic-query-text                      | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| template-injection                             | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| template-javascript-url                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| template-raw-html-binding                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| terraform-database-publicly-accessible         | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| terraform-hardcoded-credential                 | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| terraform-storage-bucket-public                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| terraform-storage-encryption-disabled          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| trust-boundary-violation                       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| typeorm-scope-unverified                       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| upload-client-filename                         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| vue-v-html-unsanitized                         | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| weak-hash                                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| web-server-directory-listing                   | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| web-server-legacy-tls                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| web-server-version-exposed                     | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| webhook-body-without-verification              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| xml-external-entities                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| xpath-injection                                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| path-traversal                                 | high     |   4 |   4 |      0 |     15 |       50% (8) |                 19% |   100% (4) |              47% | yes | provisional |
| plaintext-password-storage                     | critical |   3 |   2 |      0 |      5 |       60% (5) |                 19% |   100% (3) |              37% | no  | thin        |
| database-error-in-response                     | medium   |   4 |   2 |      0 |      8 |       67% (6) |                 27% |   100% (4) |              47% | yes | thin        |
| insecure-random-for-secret                     | high     |   4 |   1 |      0 |      7 |       80% (5) |                 34% |   100% (4) |              47% | yes | thin        |
| auth-route-without-rate-limit                  | medium   |   6 |   1 |      0 |     10 |       86% (7) |                 48% |   100% (6) |              61% | no  | provisional |
| postmessage-missing-origin-check               | medium   |  12 |   2 |      0 |     15 |      86% (14) |                 61% |  100% (12) |              78% | yes | provisional |
| open-redirect                                  | medium   |   9 |   1 |      0 |     22 |      90% (10) |                 61% |   100% (9) |              72% | yes | provisional |
| code-injection                                 | critical |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| committed-secret                               | critical |   4 |   0 |      0 |     20 |      100% (4) |                 47% |   100% (4) |              47% | no  | provisional |
| cookie-missing-security-flags                  | high     |   2 |   0 |      0 |      5 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| cors-credentials-any-origin                    | high     |   2 |   0 |      0 |      3 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| cors-origin-regex-unanchored                   | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| dockerfile-npm-install                         | low      |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| dockerfile-runs-as-root                        | medium   |   7 |   0 |      0 |     13 |      100% (7) |                 65% |   100% (7) |              65% | yes | provisional |
| dockerfile-secret-in-build                     | high     |   1 |   0 |      0 |      3 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| dockerfile-unpinned-base-image                 | low      |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| error-stack-in-response                        | medium   |   1 |   0 |      0 |      4 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| escape-replace-incomplete                      | medium   |   7 |   0 |      0 |     10 |      100% (7) |                 65% |   100% (7) |              65% | no  | provisional |
| express-cookie-auth-missing-csrf               | high     |   4 |   0 |      1 |     11 |      100% (4) |                 47% |    80% (5) |              34% | no  | provisional |
| frontend-storage-secret-token                  | medium   |   7 |   0 |      0 |      7 |      100% (7) |                 65% |   100% (7) |              65% | no  | thin        |
| github-actions-script-injection                | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| github-actions-unpinned-action                 | medium   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin        |
| hardcoded-secret                               | critical |   3 |   0 |      0 |     11 |      100% (3) |                 37% |   100% (3) |              37% | no  | provisional |
| jwt-sign-without-expiry                        | medium   |   2 |   0 |      0 |      8 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| jwt-verify-without-algorithms                  | high     |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin        |
| nest-validation-without-whitelist              | medium   |   5 |   0 |      0 |      5 |      100% (5) |                 55% |   100% (5) |              55% | yes | thin        |
| nosql-operator-injection                       | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| package-script-tls-verification-disabled       | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| regex-catastrophic-backtracking                | high     |   2 |   0 |      0 |      4 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin        |
| secret-compared-non-constant-time              | medium   |  14 |   0 |      0 |     15 |     100% (14) |                 81% |  100% (14) |              81% | yes | measured    |
| secret-in-log                                  | high     |   2 |   0 |      0 |      8 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| secret-in-url-query                            | medium   |   7 |   0 |      0 |     10 |      100% (7) |                 65% |   100% (7) |              65% | no  | provisional |
| sequelize-dynamic-query-text                   | critical |   2 |   0 |      0 |      4 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin        |
| server-action-missing-auth                     | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | provisional |
| ssrf-redirect-bypass                           | high     |   8 |   0 |      0 |     11 |      100% (8) |                 69% |   100% (8) |              69% | no  | provisional |
| ssrf-request-url                               | high     |   4 |   0 |      0 |     12 |      100% (4) |                 47% |   100% (4) |              47% | no  | provisional |
| storage-object-public-acl                      | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| template-autoescape-disabled                   | medium   |   1 |   0 |      0 |      3 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| terraform-admin-port-open-to-world             | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| tls-verification-disabled                      | high     |   3 |   0 |      0 |     10 |      100% (3) |                 37% |   100% (3) |              37% | yes | provisional |
| vm-sandbox-escape                              | critical |   5 |   0 |      0 |      6 |      100% (5) |                 55% |   100% (5) |              55% | no  | thin        |
| weak-password-hash                             | high     |   5 |   0 |      0 |     10 |      100% (5) |                 55% |   100% (5) |              55% | no  | provisional |
| zip-slip-extraction                            | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| compose-hardcoded-secret                       | high     |   0 |   0 |      0 |     14 |             - |                   - |          - |                - | no  | provisional |
| insecure-cipher                                | medium   |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin        |
| jwt-decode-for-auth                            | high     |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin        |
| knex-raw-dynamic-text                          | critical |   0 |   0 |      1 |      4 |             - |                   - |     0% (1) |               0% | no  | thin        |
| prisma-raw-unsafe-dynamic                      | critical |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin        |
| prototype-pollution                            | high     |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin        |
| typeorm-dynamic-query-text                     | critical |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin        |

## a11y

24 rules: 5 measured, 1 provisional, 8 thin, 10 unmeasured

Pooled labelled precision: 99% (132), 95% lower bound 96%

| Rule                            | Impact |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status      |
| ------------------------------- | ------ | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ----------- |
| a11y-competing-autofocus        | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-data-table-missing-headers | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-html-invalid-lang          | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| a11y-invalid-aria               | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| a11y-invalid-id-reference       | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-media-autoplay             | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| a11y-nested-interactive         | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-positive-tabindex          | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| a11y-svg-image-missing-name     | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-video-captions-review      | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-clickable-non-interactive  | high   |  22 |   1 |      0 |     25 |      96% (23) |                 81% |  100% (22) |              87% | no  | measured    |
| a11y-aria-hidden-focus          | high   |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| a11y-aria-role-missing-checked  | high   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin        |
| a11y-button-missing-name        | high   |   4 |   0 |      0 |      4 |      100% (4) |                 47% |   100% (4) |              47% | no  | thin        |
| a11y-button-missing-type        | medium |   1 |   0 |      0 |      2 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| a11y-heading-level-skipped      | low    |   3 |   0 |      0 |      4 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| a11y-html-missing-lang          | medium |  16 |   0 |      0 |     18 |     100% (16) |                 83% |  100% (16) |              83% | yes | measured    |
| a11y-iframe-missing-title       | medium |  15 |   0 |      0 |     16 |     100% (15) |                 82% |  100% (15) |              82% | no  | measured    |
| a11y-img-missing-alt            | high   |  23 |   0 |      0 |     23 |     100% (23) |                 88% |  100% (23) |              88% | no  | measured    |
| a11y-input-missing-autocomplete | low    |   3 |   0 |      0 |      9 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin        |
| a11y-link-text-not-descriptive  | medium |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| a11y-missing-form-label         | high   |  26 |   0 |      0 |     28 |     100% (26) |                 89% |  100% (26) |              89% | no  | measured    |
| a11y-placeholder-link-action    | medium |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| a11y-viewport-zoom-disabled     | high   |   7 |   0 |      0 |     11 |      100% (7) |                 65% |   100% (7) |              65% | yes | provisional |
