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

- infisical.maint skipped 3 files. Cross-file rules are unmeasured.
- juice-shop.maint skipped 39 files. Cross-file rules are unmeasured.
- juice-shop.rel skipped 39 files.
- medusa.maint skipped 22 files. Cross-file rules are unmeasured.

- **TP / FP / Missed**: reviewed true positives, reviewed false positives, and known misses recorded in the saved `bench/corpus/scores.json` snapshot. The ratios are **Precision** (`TP / (TP + FP)`) and **Recall** (`TP / (TP + Missed)`). Unreviewed findings and unknown misses are outside these denominators.
- **Precision (n) / Recall (n)** show the active sample sizes. The adjacent columns use exact one-sided 95% binomial lower bounds, displayed as whole percentages. The selected examples help compare results on this corpus. Population-level confidence would require independent, representative sampling.
- **Labels**: hand-labelled examples covered by this snapshot, including historical FPs that have since been fixed.
- **Status**: `measured` (>= 10 labels), `thin` (1-9 labels), `unmeasured` (0 labels), `not-scanned` (checker did not run in `scores.json`).

## perf

135 rules: 23 measured, 22 thin, 90 unmeasured

| Rule                                 | Impact   |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status     |
| ------------------------------------ | -------- | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ---------- |
| angular-default-change-detection     | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| angular-missing-cleanup              | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| angular-ngfor-missing-trackby        | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| angular-route-missing-title          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| angular-subscribe-without-cleanup    | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| angular-template-method-call         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| angular-track-by-index               | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| array-shift-in-fifo-drain            | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| count-then-page-serial               | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| db-duplicate-index                   | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| db-missing-index                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| db-seq-scan-heavy-table              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| db-slow-query-plan                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| db-sqlite-large-scan                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| db-unindexed-foreign-key             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| db-unused-index                      | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| dom-listener-without-cleanup         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| drizzle-last-insert-id               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| drizzle-query-in-loop                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| express-missing-compression          | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| external-call-in-transaction         | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| frontend-navigation-without-link     | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| frontend-render-blocking-script      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| guard-query-per-request              | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| heavy-media-in-request-handler       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| js-fixed-regexp-in-loop              | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| known-reads-awaited-serially         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| list-count-per-request               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| lit-missing-cleanup                  | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| llm-call-without-max-tokens          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| mikroorm-missing-identity-map-bypass | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mongo-collection-scan-observed       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mongoose-hydrate-for-to-object       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| next-client-fetched-page-content     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| next-missing-route-metadata          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| next-server-fetch-waterfall          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| next-sitewide-noindex                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| notification-send-in-loop            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| nuxt-client-fetched-page-content     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| nuxt-fetch-waterfall                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| nuxt-missing-route-metadata          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| nuxt-sitewide-noindex                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-count-for-existence              | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-filter-materialization           | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-first-materialization            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-load-then-save                   | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-top-k-materialization            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-transaction-in-loop              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-unused-count                     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| password-hash-pure-js                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| pg-count-materialization             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| pg-filter-materialization            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| pg-first-materialization             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| pg-query-in-loop                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| pg-top-k-materialization             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| pg-unreleased-checkout               | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| pool-created-per-request-or-item     | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| prisma-count-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| prisma-filter-materialization        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| prisma-first-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| prisma-top-k-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| prisma-wide-projection               | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| promise-combinator-serial-await      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| queue-add-in-loop                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| react-index-as-key                   | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| react-inline-object-in-jsx-prop      | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| react-missing-cleanup                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| react-unthrottled-input-fetch        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| rebuild-lookup-in-loop               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| redis-command-in-loop                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| redis-keys-command                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| repeated-workbook-decode             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| sequelize-missing-raw                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| solid-missing-cleanup                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| sql-select-star-in-query             | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| svelte-client-fetched-page-content   | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| svelte-each-missing-key              | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| svelte-index-as-key                  | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| svelte-load-fetch-waterfall          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| svelte-missing-cleanup               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| svelte-missing-route-metadata        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| typeorm-existence-materialization    | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| typeorm-load-then-save               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| typeorm-transaction-in-loop          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| typeorm-unused-count                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| typeorm-wide-projection              | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| vue-index-as-key                     | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| vue-v-for-missing-key                | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| vue-v-if-with-v-for                  | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| vue-watch-missing-cleanup            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-cartesian-include                | high     |   0 |   1 |      0 |      2 |        0% (1) |                  0% |          - |                - | yes | thin       |
| json-stringify-in-loop               | medium   |   1 |   2 |      0 |     10 |       33% (3) |                  2% |   100% (1) |               5% | no  | measured   |
| node-event-listener-leak             | high     |   1 |   1 |      0 |     12 |       50% (2) |                  3% |   100% (1) |               5% | no  | measured   |
| node-sync-compression-in-async       | medium   |   1 |   1 |      0 |      2 |       50% (2) |                  3% |   100% (1) |               5% | yes | thin       |
| orm-deep-offset                      | high     |   2 |   2 |      0 |      4 |       50% (4) |                 10% |   100% (2) |              22% | no  | thin       |
| unbounded-module-cache               | medium   |   2 |   1 |      0 |     14 |       67% (3) |                 14% |   100% (2) |              22% | no  | measured   |
| reduce-copy-accumulator              | medium   |   7 |   3 |      1 |     29 |      70% (10) |                 39% |    88% (8) |              53% | yes | measured   |
| array-repeated-membership            | medium   |   5 |   2 |      0 |     10 |       71% (7) |                 34% |   100% (5) |              55% | yes | measured   |
| loop-copy-accumulator                | medium   |   5 |   2 |      0 |     10 |       71% (7) |                 34% |   100% (5) |              55% | yes | measured   |
| orm-query-in-loop                    | high     |   8 |   2 |      1 |     11 |      80% (10) |                 49% |    89% (9) |              57% | yes | measured   |
| service-query-in-loop                | high     |   5 |   1 |      4 |     13 |       83% (6) |                 42% |    56% (9) |              25% | yes | measured   |
| react-component-defined-in-component | medium   |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | no  | measured   |
| array-repeated-find                  | medium   |  27 |   2 |      0 |     41 |      93% (29) |                 80% |  100% (27) |              89% | yes | measured   |
| dom-layout-thrashing                 | medium   |   1 |   0 |      0 |      2 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin       |
| filter-for-existence                 | low      |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |
| frontend-barrel-heavy-import         | low      |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin       |
| graphql-n-plus-one-resolver          | high     |   4 |   0 |      0 |     13 |      100% (4) |                 47% |   100% (4) |              47% | no  | measured   |
| index-missing-filter                 | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |
| index-missing-foreign-key            | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |
| index-missing-order                  | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| index-redundant-prefix               | low      |   7 |   0 |      0 |     10 |      100% (7) |                 65% |   100% (7) |              65% | yes | measured   |
| index-unusable-expression            | high     |   5 |   0 |      0 |      5 |      100% (5) |                 55% |   100% (5) |              55% | yes | thin       |
| index-unusable-pattern               | high     |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| json-roundtrip-clone                 | low      |   1 |   0 |      0 |     10 |      100% (1) |                  5% |   100% (1) |               5% | yes | measured   |
| list-query-overfetch                 | medium   |   7 |   0 |      0 |     10 |      100% (7) |                 65% |   100% (7) |              65% | yes | measured   |
| mongoose-missing-lean                | medium   |  13 |   0 |      0 |     22 |     100% (13) |                 79% |  100% (13) |              79% | no  | measured   |
| node-sync-crypto-in-async            | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| node-sync-fs-in-async                | medium   |  13 |   0 |      0 |     44 |     100% (13) |                 79% |  100% (13) |              79% | yes | measured   |
| password-hash-sync-in-async          | high     |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| prisma-count-for-existence           | medium   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| prisma-distinct-in-memory            | medium   |   8 |   0 |      0 |      8 |      100% (8) |                 69% |   100% (8) |              69% | yes | thin       |
| prisma-query-in-loop                 | high     |   9 |   0 |      1 |     12 |      100% (9) |                 72% |   90% (10) |              61% | yes | measured   |
| prisma-relation-count-in-list        | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| react-context-value-recreated        | low      |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | measured   |
| react-fetch-in-effect-no-abort       | low      |   2 |   0 |      0 |      4 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| serial-awaits-in-literal             | medium   |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | yes | measured   |
| session-memory-store                 | high     |   1 |   0 |      0 |      2 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin       |
| unbounded-list-query                 | high     |   6 |   0 |      0 |      9 |      100% (6) |                 61% |   100% (6) |              61% | yes | thin       |
| await-before-early-exit              | medium   |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin       |
| dom-unthrottled-scroll-resize        | low      |   0 |   0 |      0 |      6 |             - |                   - |          - |                - | yes | thin       |
| node-sync-process-in-async           | high     |   0 |   0 |      0 |     11 |             - |                   - |          - |                - | yes | measured   |
| numeric-sort-for-extreme             | low      |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin       |
| orm-count-materialization            | medium   |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin       |
| sequential-http-in-loop              | high     |   0 |   0 |      0 |      4 |             - |                   - |          - |                - | yes | thin       |
| whole-payload-in-memory              | medium   |   0 |   0 |      0 |      8 |             - |                   - |          - |                - | no  | thin       |

## rel

121 rules: 15 measured, 3 thin, 103 unmeasured

| Rule                                  | Impact   |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status     |
| ------------------------------------- | -------- | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ---------- |
| angular-async-effect-callback         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| angular-signal-mutated-in-place       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| api-enum-value-removed                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| api-removed-field                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| api-removed-operation                 | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| api-required-input                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| api-type-changed                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| assignment-in-condition               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| async-array-predicate                 | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| async-route-unhandled-rejection       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| browser-not-closed                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| check-then-update-race                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| crlf-unsafe-line-split                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| csharp-async-void                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| csharp-disposable-without-using       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| csharp-sync-task-wait-in-async        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| db-pool-client-not-released           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| discarded-error-result                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| discarded-file-write-count            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| drizzle-unfiltered-write              | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| drizzle-write-preflight               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| expo-env-missing-prefix               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| file-handle-not-closed                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| go-defer-before-error-check           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| go-error-discarded                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| go-http-call-without-deadline         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| go-http-response-body-not-closed      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| go-sql-rows-leaked                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| go-sql-rows-unchecked-err             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| interval-not-cleared                  | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| invalid-typeof-comparison             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| java-resource-without-try             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| java-shared-date-format               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| kotlin-run-blocking-in-suspend        | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| lit-state-mutated-in-place            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| loop-index-past-length                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| lossy-same-file-text-rewrite          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| migration-breaking-drop               | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-breaking-rename             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-column-type-rewrite         | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-concurrent-in-transaction   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-constraint-not-valid        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-constraint-without-index    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-index-not-concurrent        | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-missing-lock-timeout        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-mysql-lock-unspecified      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-mysql-table-copy            | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-not-null-without-default    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-set-not-null-scan           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-sqlserver-offline-index     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| migration-table-access-exclusive-lock | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| migration-table-rewrite-command       | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| migration-unparsed                    | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| migration-volatile-default            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| mongodb-uncast-id                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mongoose-aggregate-uncast-id          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mysql-last-insert-id-on-pool          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mysql-session-on-pool                 | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| nan-comparison                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| next-server-env-in-client             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| numeric-array-default-sort            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-transaction-client-escape         | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| orm-unfiltered-write                  | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| parse-failure-resets-file             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| payment-missing-idempotency-key       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| pg-advisory-lock-session              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| pg-listen-session                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| pg-transaction-on-pool                | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| pool-without-connection-timeout       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| prisma-dependent-writes               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| prisma-read-modify-write              | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| prisma-transaction-client-escape      | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| python-bare-except                    | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| python-file-not-closed                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| python-mutated-mutable-default        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| python-requests-without-timeout       | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| python-swallowed-exception            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| query-runner-not-released             | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| react-async-effect-callback           | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| react-effect-sets-state-every-render  | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| react-state-mutated-in-place          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| redis-incr-then-expire                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| retry-without-backoff                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| return-in-finally                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| return-newline                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| rust-blocking-std-in-async            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| rust-mutex-guard-across-await         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| rust-unwrap-in-production             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| same-file-stream-truncation           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| solid-async-effect-callback           | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| solid-effect-writes-read-signal       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| solid-signal-mutated-in-place         | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| sql-insert-truncated-at-semicolon     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| svelte-async-effect-callback          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| test-cleanup-after-await              | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| typeorm-transaction-client-escape     | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| uncaught-exception-continues          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| unchecked-json-cast                   | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| unreachable-code                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| upload-without-size-limit             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| vite-env-missing-prefix               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| vue-async-effect-callback             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| webhook-missing-idempotency-check     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| async-promise-executor                | high     |   5 |   3 |      0 |     12 |       63% (8) |                 29% |   100% (5) |              55% | no  | measured   |
| throw-non-error                       | medium   |   5 |   1 |      0 |      8 |       83% (6) |                 42% |   100% (5) |              55% | yes | thin       |
| async-callback-unhandled-rejection    | high     |   8 |   1 |      0 |     11 |       89% (9) |                 57% |   100% (8) |              69% | yes | measured   |
| unbounded-promise-all                 | high     |   8 |   1 |      0 |     12 |       89% (9) |                 57% |   100% (8) |              69% | no  | measured   |
| unguarded-boundary-access             | medium   |   8 |   1 |      0 |     12 |       89% (9) |                 57% |   100% (8) |              69% | yes | measured   |
| error-logged-without-stack            | low      |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | no  | measured   |
| floating-promise                      | high     |  11 |   1 |      0 |     15 |      92% (12) |                 66% |  100% (11) |              76% | yes | measured   |
| child-process-without-error-listener  | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | measured   |
| error-rethrown-without-cause          | low      |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |
| find-then-create-race                 | high     |   9 |   0 |      0 |      9 |      100% (9) |                 72% |   100% (9) |              72% | no  | thin       |
| http-call-without-timeout             | high     |   9 |   0 |      0 |     18 |      100% (9) |                 72% |   100% (9) |              72% | yes | measured   |
| json-parse-unguarded                  | medium   |   4 |   0 |      0 |     10 |      100% (4) |                 47% |   100% (4) |              47% | yes | measured   |
| promise-return-escapes-catch          | high     |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | yes | measured   |
| react-list-missing-key                | medium   |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | measured   |
| request-number-unvalidated            | medium   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| stream-pipe-unhandled-error           | high     |   4 |   0 |      0 |     10 |      100% (4) |                 47% |   100% (4) |              47% | yes | measured   |
| swallowed-error                       | medium   |   3 |   0 |      0 |     15 |      100% (3) |                 37% |   100% (3) |              37% | no  | measured   |
| switch-not-exhaustive                 | medium   |   2 |   0 |      0 |     10 |      100% (2) |                 22% |   100% (2) |              22% | no  | measured   |

## maint

31 rules: 15 measured, 2 thin, 14 unmeasured

| Rule                          | Impact |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status     |
| ----------------------------- | ------ | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ---------- |
| arguments-object              | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| data-access-boundary          | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| explicit-any                  | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| file-placement                | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| folder-boundary               | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| node-callback-api             | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| python-interactive-debugger   | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| query-mutates-state           | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| redundant-promise-wrapper     | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| then-chain-in-async           | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| unsafe-wide-type              | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| unused-dependency             | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| unused-local-function         | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| var-declaration               | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| double-type-assertion         | low    |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | no  | measured   |
| high-branch-complexity        | medium |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | yes | measured   |
| large-class                   | low    |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | no  | measured   |
| unused-export                 | low    |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | yes | measured   |
| deep-control-flow             | low    |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |
| dependency-cycle              | high   |   9 |   0 |      0 |      9 |      100% (9) |                 72% |   100% (9) |              72% | yes | thin       |
| deprecated-node-api           | medium |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |
| duplicate-implementation      | medium |  12 |   0 |      0 |     12 |     100% (12) |                 78% |  100% (12) |              78% | yes | measured   |
| focused-test-committed        | medium |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| large-module                  | low    |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | yes | measured   |
| long-parameter-list           | low    |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | yes | measured   |
| stray-console                 | low    |   6 |   0 |      0 |     10 |      100% (6) |                 61% |   100% (6) |              61% | yes | measured   |
| ts-suppression-without-reason | low    |   8 |   0 |      0 |     10 |      100% (8) |                 69% |   100% (8) |              69% | no  | measured   |
| tsconfig-strict-disabled      | medium |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | no  | measured   |
| unreferenced-file             | low    |   5 |   0 |      0 |     10 |      100% (5) |                 55% |   100% (5) |              55% | no  | measured   |
| unused-import                 | low    |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |
| unused-local-variable         | low    |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |

## sec

131 rules: 17 measured, 27 thin, 87 unmeasured

| Rule                                           | Impact   |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status     |
| ---------------------------------------------- | -------- | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ---------- |
| angular-bypass-security-trust                  | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| azure-pipelines-script-injection               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| bcrypt-low-cost                                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| bitbucket-pipelines-script-injection           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| bitbucket-pipelines-unpinned-image             | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| circleci-script-injection                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| circleci-unpinned-image                        | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| circleci-unpinned-orb                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| client-env-secret-exposed                      | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| command-injection                              | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| config-cors-credentials-any-origin             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| config-unsafe-security-header                  | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| csharp-binaryformatter-request-deserialization | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| dependency-known-vulnerability                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| discarded-signature-verification-result        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| dockerfile-add-remote-url                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| dockerfile-npm-install                         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| dom-xss-sink                                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| drizzle-scope-unverified                       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| drizzle-sql-raw-dynamic                        | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| express-missing-helmet                         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| github-actions-pull-request-target-checkout    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| github-actions-script-injection                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| github-actions-unpinned-action                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| gitlab-ci-script-injection                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| gitlab-ci-unpinned-image                       | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| gitlab-ci-unpinned-include                     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| graphql-batching-unbounded                     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| graphql-introspection-enabled                  | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| graphql-query-depth-unbounded                  | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| hosting-redirect-external-wildcard             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| insecure-cipher                                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| insecure-deserialization                       | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| java-des-cipher                                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| java-objectinputstream-request-deserialization | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| jenkinsfile-credential-interpolation           | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| jenkinsfile-script-injection                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| js-yaml-unsafe-schema                          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| jsx-javascript-url                             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| jwt-none-algorithm                             | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| jwt-weak-secret-literal                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| knex-scope-unverified                          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| kubernetes-privileged-container                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| kysely-scope-unverified                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| kysely-sql-raw-dynamic                         | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| ldap-filter-injection                          | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mass-assignment                                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mikro-orm-dynamic-query-text                   | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mikro-orm-scope-unverified                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mongodb-scope-unverified                       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mongoose-scope-unverified                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| mysql-dynamic-query-text                       | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| mysql-object-placeholder-injection             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| next-image-any-remote-host                     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| nginx-proxy-pass-request-host                  | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| package-script-remote-code                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| package-script-tls-verification-disabled       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| password-hash-in-response                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| pg-dynamic-query-text                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| prisma-operator-injection                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| prisma-scope-unverified                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| raw-content-disposition-filename               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| react-dangerously-set-inner-html               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| reflected-xss-response                         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| regex-from-input                               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| request-selected-executable                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| sequelize-scope-unverified                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| sqlite-dynamic-query-text                      | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| template-injection                             | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| template-javascript-url                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| template-raw-html-binding                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| terraform-admin-port-open-to-world             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| terraform-database-publicly-accessible         | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| terraform-hardcoded-credential                 | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| terraform-storage-bucket-public                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| terraform-storage-encryption-disabled          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| trust-boundary-violation                       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| typeorm-scope-unverified                       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| upload-client-filename                         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| vue-v-html-unsanitized                         | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| weak-hash                                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| web-server-directory-listing                   | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| web-server-legacy-tls                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| web-server-version-exposed                     | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| webhook-body-without-verification              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| xml-external-entities                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| xpath-injection                                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| plaintext-password-storage                     | critical |   3 |   2 |      0 |      5 |       60% (5) |                 19% |   100% (3) |              37% | no  | thin       |
| postmessage-missing-origin-check               | medium   |   3 |   2 |      0 |      5 |       60% (5) |                 19% |   100% (3) |              37% | yes | thin       |
| path-traversal                                 | high     |   4 |   2 |      0 |     10 |       67% (6) |                 27% |   100% (4) |              47% | yes | measured   |
| insecure-random-for-secret                     | high     |   3 |   1 |      0 |      6 |       75% (4) |                 25% |   100% (3) |              37% | yes | thin       |
| secret-in-url-query                            | medium   |   7 |   2 |      0 |     10 |       78% (9) |                 45% |   100% (7) |              65% | no  | measured   |
| vm-sandbox-escape                              | critical |   5 |   1 |      0 |      6 |       83% (6) |                 42% |   100% (5) |              55% | no  | thin       |
| auth-route-without-rate-limit                  | medium   |   6 |   1 |      0 |     10 |       86% (7) |                 48% |   100% (6) |              61% | no  | measured   |
| open-redirect                                  | medium   |   9 |   1 |      0 |     22 |      90% (10) |                 61% |   100% (9) |              72% | yes | measured   |
| code-injection                                 | critical |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin       |
| committed-secret                               | critical |   4 |   0 |      0 |     20 |      100% (4) |                 47% |   100% (4) |              47% | no  | measured   |
| cookie-missing-security-flags                  | high     |   2 |   0 |      0 |      5 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| cors-credentials-any-origin                    | high     |   2 |   0 |      0 |      3 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| cors-origin-regex-unanchored                   | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| database-error-in-response                     | medium   |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| dockerfile-runs-as-root                        | medium   |   7 |   0 |      0 |     13 |      100% (7) |                 65% |   100% (7) |              65% | yes | measured   |
| dockerfile-secret-in-build                     | high     |   1 |   0 |      0 |      2 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin       |
| dockerfile-unpinned-base-image                 | low      |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin       |
| error-stack-in-response                        | medium   |   1 |   0 |      0 |      3 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| escape-replace-incomplete                      | medium   |   7 |   0 |      0 |     10 |      100% (7) |                 65% |   100% (7) |              65% | no  | measured   |
| express-cookie-auth-missing-csrf               | high     |   4 |   0 |      1 |     11 |      100% (4) |                 47% |    80% (5) |              34% | no  | measured   |
| frontend-storage-secret-token                  | medium   |   6 |   0 |      0 |      6 |      100% (6) |                 61% |   100% (6) |              61% | no  | thin       |
| hardcoded-secret                               | critical |   3 |   0 |      0 |     11 |      100% (3) |                 37% |   100% (3) |              37% | no  | measured   |
| jwt-sign-without-expiry                        | medium   |   2 |   0 |      0 |      7 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| jwt-verify-without-algorithms                  | high     |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin       |
| nest-validation-without-whitelist              | medium   |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin       |
| nosql-operator-injection                       | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | yes | measured   |
| regex-catastrophic-backtracking                | high     |   1 |   0 |      0 |      3 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin       |
| secret-compared-non-constant-time              | medium   |  14 |   0 |      0 |     15 |     100% (14) |                 81% |  100% (14) |              81% | yes | measured   |
| secret-in-log                                  | high     |   1 |   0 |      0 |      7 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| sequelize-dynamic-query-text                   | critical |   2 |   0 |      0 |      4 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin       |
| server-action-missing-auth                     | high     |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | measured   |
| ssrf-redirect-bypass                           | high     |   8 |   0 |      0 |     11 |      100% (8) |                 69% |   100% (8) |              69% | no  | measured   |
| ssrf-request-url                               | high     |   4 |   0 |      0 |     12 |      100% (4) |                 47% |   100% (4) |              47% | no  | measured   |
| storage-object-public-acl                      | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| template-autoescape-disabled                   | medium   |   1 |   0 |      0 |      3 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin       |
| tls-verification-disabled                      | high     |   3 |   0 |      0 |     10 |      100% (3) |                 37% |   100% (3) |              37% | yes | measured   |
| weak-password-hash                             | high     |   5 |   0 |      0 |     10 |      100% (5) |                 55% |   100% (5) |              55% | no  | measured   |
| zip-slip-extraction                            | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin       |
| compose-hardcoded-secret                       | high     |   0 |   0 |      0 |     14 |             - |                   - |          - |                - | no  | measured   |
| jwt-decode-for-auth                            | high     |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin       |
| knex-raw-dynamic-text                          | critical |   0 |   0 |      1 |      4 |             - |                   - |     0% (1) |               0% | no  | thin       |
| prisma-raw-unsafe-dynamic                      | critical |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin       |
| prototype-pollution                            | high     |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin       |
| typeorm-dynamic-query-text                     | critical |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin       |

## a11y

24 rules: 5 measured, 1 thin, 18 unmeasured

| Rule                            | Impact |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status     |
| ------------------------------- | ------ | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ---------- |
| a11y-aria-hidden-focus          | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-aria-role-missing-checked  | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-button-missing-name        | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-button-missing-type        | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| a11y-competing-autofocus        | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-data-table-missing-headers | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-heading-level-skipped      | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-html-invalid-lang          | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| a11y-input-missing-autocomplete | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| a11y-invalid-aria               | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| a11y-invalid-id-reference       | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-link-text-not-descriptive  | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-media-autoplay             | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| a11y-nested-interactive         | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-placeholder-link-action    | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-positive-tabindex          | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured |
| a11y-svg-image-missing-name     | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-video-captions-review      | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured |
| a11y-clickable-non-interactive  | high   |   9 |   1 |      0 |     10 |      90% (10) |                 61% |   100% (9) |              72% | no  | measured   |
| a11y-html-missing-lang          | medium |   8 |   0 |      0 |     10 |      100% (8) |                 69% |   100% (8) |              69% | yes | measured   |
| a11y-iframe-missing-title       | medium |   7 |   0 |      1 |      9 |      100% (7) |                 65% |    88% (8) |              53% | no  | thin       |
| a11y-img-missing-alt            | high   |  10 |   0 |      0 |     10 |     100% (10) |                 74% |  100% (10) |              74% | no  | measured   |
| a11y-missing-form-label         | high   |   9 |   0 |      0 |     10 |      100% (9) |                 72% |   100% (9) |              72% | no  | measured   |
| a11y-viewport-zoom-disabled     | high   |   6 |   0 |      0 |     10 |      100% (6) |                 61% |   100% (6) |              61% | yes | measured   |
