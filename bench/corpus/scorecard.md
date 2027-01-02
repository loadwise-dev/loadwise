# Rule scorecard

## Corpus coverage & legend

Manifest repositories: 31

| Checker | Scanned | Skipped / Not Scanned |
| ------- | ------: | --------------------- |
| perf    |   31/31 | none                  |
| rel     |   31/31 | none                  |
| maint   |   31/31 | none                  |
| sec     |   31/31 | none                  |
| a11y    |   31/31 | none                  |

Scanned counts include partial runs. Findings and labels in the skipped files are outside the scores.

- juice-shop.maint skipped 39 files. Cross-file rules are unmeasured.
- juice-shop.rel skipped 39 files.

- **TP / FP / Missed**: reviewed true positives, reviewed false positives, and known misses recorded in the saved `bench/corpus/scores.json` snapshot. The ratios are **Precision** (`TP / (TP + FP)`) and **Recall** (`TP / (TP + Missed)`). Unreviewed findings and unknown misses are outside these denominators.
- **Precision (n) / Recall (n)** show the active sample sizes. The adjacent columns use exact one-sided 95% binomial lower bounds, displayed as whole percentages. The selected examples help compare results on this corpus. Population-level confidence would require independent, representative sampling.
- **Labels**: hand-labelled examples covered by this snapshot, including historical FPs that have since been fixed.
- **Status**: `measured` means at least 10 labels and a 95% lower bound for precision at or above the 80% floor before rounding.
- `provisional` means at least 10 labels with either a lower bound below the floor or no labelled TP or FP to estimate precision.
- `thin` means 1-9 labels, and `unmeasured` means no labels.
- `not-scanned` means the checker did not run in `scores.json`.

## perf

135 rules: 3 measured, 27 provisional, 31 thin, 74 unmeasured

Pooled labelled precision: 99% (214), 95% lower bound 97%

| Rule                                 | Impact   |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status      |
| ------------------------------------ | -------- | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ----------- |
| angular-default-change-detection     | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| angular-missing-cleanup              | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| angular-ngfor-missing-trackby        | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| angular-route-missing-title          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| angular-subscribe-without-cleanup    | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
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
| dom-listener-without-cleanup         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| drizzle-last-insert-id               | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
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
| pg-top-k-materialization             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| pg-unreleased-checkout               | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| pool-created-per-request-or-item     | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-count-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-filter-materialization        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-first-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-top-k-materialization         | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| promise-combinator-serial-await      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| queue-add-in-loop                    | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| react-index-as-key                   | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| react-inline-object-in-jsx-prop      | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| react-unthrottled-input-fetch        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| rebuild-lookup-in-loop               | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| redis-keys-command                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| repeated-workbook-decode             | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| solid-missing-cleanup                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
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
| react-component-defined-in-component | medium   |  14 |   2 |      0 |     18 |      88% (16) |                 66% |  100% (14) |              81% | no  | provisional |
| array-repeated-find                  | medium   |  19 |   0 |      8 |     67 |     100% (19) |                 85% |   70% (27) |              53% | yes | measured    |
| array-repeated-membership            | medium   |   2 |   0 |      3 |     15 |      100% (2) |                 22% |    40% (5) |               8% | yes | provisional |
| dom-layout-thrashing                 | medium   |   1 |   0 |      0 |      5 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| dom-unthrottled-scroll-resize        | low      |   2 |   0 |      0 |      9 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| filter-for-existence                 | low      |   4 |   0 |      6 |     15 |      100% (4) |                 47% |   40% (10) |              15% | yes | provisional |
| frontend-render-blocking-script      | medium   |   3 |   0 |      0 |      8 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| graphql-n-plus-one-resolver          | high     |   1 |   0 |      3 |     15 |      100% (1) |                  5% |    25% (4) |               1% | no  | provisional |
| index-missing-filter                 | high     |  10 |   0 |      0 |     15 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| index-missing-foreign-key            | high     |   8 |   0 |      2 |     13 |      100% (8) |                 69% |   80% (10) |              49% | yes | provisional |
| index-redundant-prefix               | low      |  26 |   0 |      1 |     31 |     100% (26) |                 89% |   96% (27) |              84% | yes | measured    |
| index-unusable-expression            | high     |   5 |   0 |      0 |      5 |      100% (5) |                 55% |   100% (5) |              55% | yes | thin        |
| index-unusable-pattern               | high     |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| json-stringify-in-loop               | medium   |   1 |   0 |      1 |     59 |      100% (1) |                  5% |    50% (2) |               3% | no  | provisional |
| list-query-overfetch                 | medium   |   2 |   0 |      8 |     16 |      100% (2) |                 22% |   20% (10) |               4% | yes | provisional |
| loop-copy-accumulator                | medium   |   2 |   0 |      3 |     31 |      100% (2) |                 22% |    40% (5) |               8% | yes | provisional |
| node-event-listener-leak             | high     |   5 |   0 |      6 |     55 |      100% (5) |                 55% |   45% (11) |              20% | no  | provisional |
| node-sync-crypto-in-async            | high     |   1 |   0 |      1 |      3 |      100% (1) |                  5% |    50% (2) |               3% | yes | thin        |
| node-sync-fs-in-async                | medium   |   4 |   0 |     10 |     62 |      100% (4) |                 47% |   29% (14) |              10% | yes | provisional |
| node-sync-process-in-async           | high     |   1 |   0 |      0 |     13 |      100% (1) |                  5% |   100% (1) |               5% | yes | provisional |
| orm-query-in-loop                    | high     |   4 |   0 |      7 |     21 |      100% (4) |                 47% |   36% (11) |              14% | yes | provisional |
| password-hash-sync-in-async          | high     |   8 |   0 |      0 |      8 |      100% (8) |                 69% |   100% (8) |              69% | yes | thin        |
| prisma-count-for-existence           | medium   |   3 |   0 |      1 |      4 |      100% (3) |                 37% |    75% (4) |              25% | yes | thin        |
| prisma-distinct-in-memory            | medium   |   5 |   0 |      3 |     13 |      100% (5) |                 55% |    63% (8) |              29% | yes | provisional |
| prisma-query-in-loop                 | high     |   3 |   0 |      7 |     24 |      100% (3) |                 37% |   30% (10) |               9% | yes | provisional |
| prisma-relation-count-in-list        | medium   |   6 |   0 |      0 |      6 |      100% (6) |                 61% |   100% (6) |              61% | yes | thin        |
| react-context-value-recreated        | low      |  13 |   0 |     40 |     67 |     100% (13) |                 79% |   25% (53) |              15% | no  | provisional |
| react-fetch-in-effect-no-abort       | low      |   1 |   0 |      1 |     10 |      100% (1) |                  5% |    50% (2) |               3% | yes | provisional |
| react-missing-cleanup                | medium   |   2 |   0 |      0 |     15 |      100% (2) |                 22% |   100% (2) |              22% | yes | provisional |
| reduce-copy-accumulator              | medium   |  29 |   0 |     21 |    160 |     100% (29) |                 90% |   58% (50) |              45% | yes | measured    |
| sequelize-missing-raw                | medium   |   4 |   0 |      0 |      4 |      100% (4) |                 47% |   100% (4) |              47% | no  | thin        |
| sequential-http-in-loop              | high     |   1 |   0 |      0 |     12 |      100% (1) |                  5% |   100% (1) |               5% | yes | provisional |
| serial-awaits-in-literal             | medium   |   4 |   0 |     15 |     33 |      100% (4) |                 47% |   21% (19) |               8% | yes | provisional |
| service-query-in-loop                | high     |   3 |   0 |      6 |     15 |      100% (3) |                 37% |    33% (9) |              10% | yes | provisional |
| session-memory-store                 | high     |   4 |   0 |      0 |      5 |      100% (4) |                 47% |   100% (4) |              47% | no  | thin        |
| unbounded-list-query                 | high     |   3 |   0 |      3 |     10 |      100% (3) |                 37% |    50% (6) |              15% | yes | provisional |
| vue-index-as-key                     | low      |   3 |   0 |      1 |      6 |      100% (3) |                 37% |    75% (4) |              25% | no  | thin        |
| vue-v-for-missing-key                | low      |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| vue-watch-missing-cleanup            | medium   |   1 |   0 |      1 |      2 |      100% (1) |                  5% |    50% (2) |               3% | no  | thin        |
| angular-template-method-call         | low      |   0 |   0 |      0 |      3 |             - |                   - |          - |                - | no  | thin        |
| await-before-early-exit              | medium   |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin        |
| drizzle-query-in-loop                | high     |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin        |
| frontend-barrel-heavy-import         | low      |   0 |   0 |      5 |      5 |             - |                   - |     0% (5) |               0% | yes | thin        |
| frontend-navigation-without-link     | low      |   0 |   0 |      0 |     14 |             - |                   - |          - |                - | no  | provisional |
| guard-query-per-request              | medium   |   0 |   0 |      1 |      1 |             - |                   - |     0% (1) |               0% | yes | thin        |
| index-missing-order                  | medium   |   0 |   0 |      1 |      3 |             - |                   - |     0% (1) |               0% | yes | thin        |
| json-roundtrip-clone                 | low      |   0 |   0 |      1 |     22 |             - |                   - |     0% (1) |               0% | yes | provisional |
| mongoose-missing-lean                | medium   |   0 |   0 |     13 |     22 |             - |                   - |    0% (13) |               0% | yes | provisional |
| next-missing-route-metadata          | medium   |   0 |   0 |      1 |      1 |             - |                   - |     0% (1) |               0% | no  | thin        |
| node-sync-compression-in-async       | medium   |   0 |   0 |      3 |      5 |             - |                   - |     0% (3) |               0% | yes | thin        |
| numeric-sort-for-extreme             | low      |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin        |
| nuxt-missing-route-metadata          | medium   |   0 |   0 |      0 |      4 |             - |                   - |          - |                - | no  | thin        |
| orm-cartesian-include                | high     |   0 |   0 |      0 |      4 |             - |                   - |          - |                - | yes | thin        |
| orm-count-materialization            | medium   |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin        |
| orm-deep-offset                      | high     |   0 |   0 |      4 |      7 |             - |                   - |     0% (4) |               0% | no  | thin        |
| pg-query-in-loop                     | high     |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin        |
| prisma-wide-projection               | low      |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | no  | thin        |
| redis-command-in-loop                | high     |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin        |
| sql-select-star-in-query             | low      |   0 |   0 |      0 |      7 |             - |                   - |          - |                - | no  | thin        |
| unbounded-module-cache               | medium   |   0 |   0 |      3 |     25 |             - |                   - |     0% (3) |               0% | no  | provisional |
| whole-payload-in-memory              | medium   |   0 |   0 |      0 |     10 |             - |                   - |          - |                - | no  | provisional |

## rel

121 rules: 4 measured, 14 provisional, 16 thin, 87 unmeasured

Pooled labelled precision: 100% (166), 95% lower bound 98%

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
| check-then-update-race                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| crlf-unsafe-line-split                | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| csharp-async-void                     | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| csharp-disposable-without-using       | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| csharp-sync-task-wait-in-async        | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| db-pool-client-not-released           | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| discarded-error-result                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| discarded-file-write-count            | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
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
| numeric-array-default-sort            | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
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
| typeorm-transaction-client-escape     | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| upload-without-size-limit             | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| webhook-missing-idempotency-check     | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| async-array-predicate                 | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| async-callback-unhandled-rejection    | high     |   5 |   0 |      8 |     28 |      100% (5) |                 55% |   38% (13) |              17% | yes | provisional |
| async-promise-executor                | high     |   5 |   0 |      3 |     20 |      100% (5) |                 55% |    63% (8) |              29% | no  | provisional |
| child-process-without-error-listener  | high     |   8 |   0 |      3 |     17 |      100% (8) |                 69% |   73% (11) |              44% | no  | provisional |
| error-logged-without-stack            | low      |  16 |   0 |      6 |     32 |     100% (16) |                 83% |   73% (22) |              53% | no  | measured    |
| error-rethrown-without-cause          | low      |  11 |   0 |      0 |     13 |     100% (11) |                 76% |  100% (11) |              76% | yes | provisional |
| file-handle-not-closed                | high     |   1 |   0 |      0 |      2 |      100% (1) |                  5% |   100% (1) |               5% | yes | thin        |
| find-then-create-race                 | high     |  10 |   0 |      1 |     13 |     100% (10) |                 74% |   91% (11) |              64% | no  | provisional |
| floating-promise                      | high     |  21 |   0 |     10 |     48 |     100% (21) |                 87% |   68% (31) |              51% | yes | measured    |
| http-call-without-timeout             | high     |  30 |   0 |     16 |     81 |     100% (30) |                 90% |   65% (46) |              52% | yes | measured    |
| json-parse-unguarded                  | medium   |   2 |   0 |      3 |     34 |      100% (2) |                 22% |    40% (5) |               8% | yes | provisional |
| parse-failure-resets-file             | high     |   1 |   0 |      0 |      1 |      100% (1) |                  5% |   100% (1) |               5% | no  | thin        |
| promise-return-escapes-catch          | high     |  10 |   0 |      7 |     28 |     100% (10) |                 74% |   59% (17) |              36% | yes | provisional |
| react-list-missing-key                | medium   |  17 |   0 |      0 |     17 |     100% (17) |                 84% |  100% (17) |              84% | no  | measured    |
| stream-pipe-unhandled-error           | high     |   3 |   0 |      5 |     26 |      100% (3) |                 37% |    38% (8) |              11% | yes | provisional |
| swallowed-error                       | medium   |   2 |   0 |     11 |     68 |      100% (2) |                 22% |   15% (13) |               3% | no  | provisional |
| switch-not-exhaustive                 | medium   |   1 |   0 |      3 |     20 |      100% (1) |                  5% |    25% (4) |               1% | no  | provisional |
| throw-non-error                       | medium   |   6 |   0 |      1 |     19 |      100% (6) |                 61% |    86% (7) |              48% | yes | provisional |
| unbounded-promise-all                 | high     |   1 |   0 |     22 |     63 |      100% (1) |                  5% |    4% (23) |               0% | no  | provisional |
| uncaught-exception-continues          | high     |   4 |   0 |      0 |      6 |      100% (4) |                 47% |   100% (4) |              47% | no  | thin        |
| unguarded-boundary-access             | medium   |   4 |   0 |      7 |     35 |      100% (4) |                 47% |   36% (11) |              14% | yes | provisional |
| unreachable-code                      | medium   |   7 |   0 |      0 |      9 |      100% (7) |                 65% |   100% (7) |              65% | yes | thin        |
| async-route-unhandled-rejection       | high     |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin        |
| browser-not-closed                    | high     |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin        |
| drizzle-unfiltered-write              | critical |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | yes | thin        |
| interval-not-cleared                  | medium   |   0 |   0 |      0 |      6 |             - |                   - |          - |                - | no  | thin        |
| orm-unfiltered-write                  | critical |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | no  | thin        |
| request-number-unvalidated            | medium   |   0 |   0 |      2 |      3 |             - |                   - |     0% (2) |               0% | yes | thin        |
| retry-without-backoff                 | medium   |   0 |   0 |      1 |      4 |             - |                   - |     0% (1) |               0% | yes | thin        |
| return-in-finally                     | high     |   0 |   0 |      1 |      3 |             - |                   - |     0% (1) |               0% | yes | thin        |
| test-cleanup-after-await              | medium   |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin        |
| unchecked-json-cast                   | medium   |   0 |   0 |      4 |     11 |             - |                   - |     0% (4) |               0% | no  | provisional |
| vite-env-missing-prefix               | high     |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | no  | thin        |
| vue-async-effect-callback             | medium   |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin        |

## maint

31 rules: 9 measured, 10 provisional, 5 thin, 7 unmeasured

Pooled labelled precision: 95% (455), 95% lower bound 92%

| Rule                          | Impact |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status      |
| ----------------------------- | ------ | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ----------- |
| data-access-boundary          | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| file-placement                | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| folder-boundary               | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| python-interactive-debugger   | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| query-mutates-state           | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| redundant-promise-wrapper     | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| unused-dependency             | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| large-class                   | low    |  16 |   3 |      0 |     20 |      84% (19) |                 64% |  100% (16) |              83% | no  | provisional |
| explicit-any                  | low    |  30 |   4 |      0 |     36 |      88% (34) |                 75% |  100% (30) |              90% | no  | provisional |
| unreferenced-file             | low    |   8 |   1 |      0 |     15 |       89% (9) |                 57% |   100% (8) |              69% | no  | provisional |
| long-parameter-list           | low    |  19 |   2 |      0 |     23 |      90% (21) |                 73% |  100% (19) |              85% | yes | provisional |
| double-type-assertion         | low    |  36 |   3 |      0 |     46 |      92% (39) |                 81% |  100% (36) |              92% | no  | measured    |
| dependency-cycle              | high   |  13 |   1 |      0 |     14 |      93% (14) |                 70% |  100% (13) |              79% | yes | provisional |
| duplicate-implementation      | medium |  40 |   3 |      4 |     51 |      93% (43) |                 83% |   91% (44) |              80% | yes | measured    |
| large-module                  | low    |  40 |   3 |      0 |     47 |      93% (43) |                 83% |  100% (40) |              93% | yes | measured    |
| unused-export                 | low    |  14 |   1 |      0 |     16 |      93% (15) |                 72% |  100% (14) |              81% | yes | provisional |
| deep-control-flow             | low    |  43 |   3 |      0 |     49 |      93% (46) |                 84% |  100% (43) |              93% | yes | measured    |
| tsconfig-strict-disabled      | medium |  16 |   1 |      0 |     20 |      94% (17) |                 75% |  100% (16) |              83% | no  | provisional |
| arguments-object              | low    |   3 |   0 |      0 |      4 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| deprecated-node-api           | medium |  14 |   0 |      0 |     14 |     100% (14) |                 81% |  100% (14) |              81% | yes | measured    |
| focused-test-committed        | medium |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin        |
| high-branch-complexity        | medium |  46 |   0 |      0 |     48 |     100% (46) |                 94% |  100% (46) |              94% | yes | measured    |
| stray-console                 | low    |  10 |   0 |      0 |     24 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| then-chain-in-async           | low    |  13 |   0 |      0 |     14 |     100% (13) |                 79% |  100% (13) |              79% | no  | provisional |
| ts-suppression-without-reason | low    |  18 |   0 |      0 |     21 |     100% (18) |                 85% |  100% (18) |              85% | no  | measured    |
| unsafe-wide-type              | low    |   4 |   0 |      0 |      7 |      100% (4) |                 47% |   100% (4) |              47% | no  | thin        |
| unused-import                 | low    |  19 |   0 |      0 |     20 |     100% (19) |                 85% |  100% (19) |              85% | yes | measured    |
| unused-local-function         | low    |   6 |   0 |      0 |      6 |      100% (6) |                 61% |   100% (6) |              61% | yes | thin        |
| unused-local-variable         | low    |  16 |   0 |      0 |     16 |     100% (16) |                 83% |  100% (16) |              83% | yes | measured    |
| var-declaration               | low    |   3 |   0 |      0 |      4 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin        |
| node-callback-api             | low    |   0 |   0 |      4 |     10 |             - |                   - |     0% (4) |               0% | no  | provisional |

## sec

131 rules: 1 measured, 24 provisional, 28 thin, 78 unmeasured

Pooled labelled precision: 95% (73), 95% lower bound 88%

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
| csharp-binaryformatter-request-deserialization | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| dependency-known-vulnerability                 | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| discarded-signature-verification-result        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| dockerfile-add-remote-url                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| dom-xss-sink                                   | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| drizzle-scope-unverified                       | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| drizzle-sql-raw-dynamic                        | critical |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| express-missing-helmet                         | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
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
| pg-dynamic-query-text                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| prisma-operator-injection                      | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| prisma-scope-unverified                        | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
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
| weak-hash                                      | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| web-server-directory-listing                   | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| web-server-version-exposed                     | low      |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| webhook-body-without-verification              | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| xml-external-entities                          | medium   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| xpath-injection                                | high     |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| secret-compared-non-constant-time              | medium   |  24 |   4 |      1 |     30 |      86% (28) |                 70% |   96% (25) |              82% | yes | provisional |
| committed-secret                               | critical |   5 |   0 |      1 |     31 |      100% (5) |                 55% |    83% (6) |              42% | no  | provisional |
| github-actions-unpinned-action                 | medium   |  39 |   0 |      0 |     39 |     100% (39) |                 93% |  100% (39) |              93% | no  | measured    |
| hardcoded-secret                               | critical |   1 |   0 |      3 |     16 |      100% (1) |                  5% |    25% (4) |               1% | no  | provisional |
| auth-route-without-rate-limit                  | medium   |   0 |   0 |      8 |     25 |             - |                   - |     0% (8) |               0% | no  | provisional |
| code-injection                                 | critical |   0 |   0 |      3 |      3 |             - |                   - |     0% (3) |               0% | no  | thin        |
| compose-hardcoded-secret                       | high     |   0 |   0 |      3 |     18 |             - |                   - |     0% (3) |               0% | no  | provisional |
| config-unsafe-security-header                  | low      |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | no  | thin        |
| cookie-missing-security-flags                  | high     |   0 |   0 |      2 |      6 |             - |                   - |     0% (2) |               0% | yes | thin        |
| cors-credentials-any-origin                    | high     |   0 |   0 |      2 |      6 |             - |                   - |     0% (2) |               0% | yes | thin        |
| cors-origin-regex-unanchored                   | medium   |   0 |   0 |      1 |      1 |             - |                   - |     0% (1) |               0% | yes | thin        |
| database-error-in-response                     | medium   |   0 |   0 |      6 |     10 |             - |                   - |     0% (6) |               0% | yes | provisional |
| dockerfile-npm-install                         | low      |   0 |   0 |      3 |      3 |             - |                   - |     0% (3) |               0% | no  | thin        |
| dockerfile-runs-as-root                        | medium   |   0 |   0 |     14 |     32 |             - |                   - |    0% (14) |               0% | yes | provisional |
| dockerfile-secret-in-build                     | high     |   0 |   0 |      1 |      6 |             - |                   - |     0% (1) |               0% | no  | thin        |
| dockerfile-unpinned-base-image                 | low      |   0 |   0 |      3 |      4 |             - |                   - |     0% (3) |               0% | no  | thin        |
| error-stack-in-response                        | medium   |   0 |   0 |      1 |      4 |             - |                   - |     0% (1) |               0% | yes | thin        |
| escape-replace-incomplete                      | medium   |   0 |   0 |      8 |     22 |             - |                   - |     0% (8) |               0% | no  | provisional |
| express-cookie-auth-missing-csrf               | high     |   0 |   0 |      1 |     11 |             - |                   - |     0% (1) |               0% | no  | provisional |
| frontend-storage-secret-token                  | medium   |   0 |   0 |      9 |     13 |             - |                   - |     0% (9) |               0% | no  | provisional |
| github-actions-pull-request-target-checkout    | high     |   0 |   0 |      0 |      3 |             - |                   - |          - |                - | no  | thin        |
| github-actions-script-injection                | high     |   0 |   0 |      1 |      3 |             - |                   - |     0% (1) |               0% | no  | thin        |
| insecure-cipher                                | medium   |   0 |   0 |      0 |      3 |             - |                   - |          - |                - | yes | thin        |
| insecure-random-for-secret                     | high     |   0 |   0 |      5 |     10 |             - |                   - |     0% (5) |               0% | yes | provisional |
| jwt-decode-for-auth                            | high     |   0 |   0 |      0 |      3 |             - |                   - |          - |                - | no  | thin        |
| jwt-sign-without-expiry                        | medium   |   0 |   0 |      6 |     12 |             - |                   - |     0% (6) |               0% | yes | provisional |
| jwt-verify-without-algorithms                  | high     |   0 |   0 |      3 |      6 |             - |                   - |     0% (3) |               0% | yes | thin        |
| knex-raw-dynamic-text                          | critical |   0 |   0 |      0 |      4 |             - |                   - |          - |                - | no  | thin        |
| nest-validation-without-whitelist              | medium   |   0 |   0 |      6 |      9 |             - |                   - |     0% (6) |               0% | yes | thin        |
| nosql-operator-injection                       | high     |   0 |   0 |     10 |     10 |             - |                   - |    0% (10) |               0% | yes | provisional |
| open-redirect                                  | medium   |   0 |   0 |      9 |     33 |             - |                   - |     0% (9) |               0% | yes | provisional |
| package-script-tls-verification-disabled       | medium   |   0 |   0 |      1 |      1 |             - |                   - |     0% (1) |               0% | no  | thin        |
| path-traversal                                 | high     |   0 |   0 |      4 |     25 |             - |                   - |     0% (4) |               0% | yes | provisional |
| plaintext-password-storage                     | critical |   0 |   0 |      4 |      9 |             - |                   - |     0% (4) |               0% | no  | thin        |
| postmessage-missing-origin-check               | medium   |   0 |   0 |     12 |     20 |             - |                   - |    0% (12) |               0% | yes | provisional |
| prisma-raw-unsafe-dynamic                      | critical |   0 |   0 |      0 |      3 |             - |                   - |          - |                - | yes | thin        |
| prototype-pollution                            | high     |   0 |   0 |      0 |      3 |             - |                   - |          - |                - | no  | thin        |
| regex-catastrophic-backtracking                | high     |   0 |   0 |      6 |     11 |             - |                   - |     0% (6) |               0% | no  | provisional |
| secret-in-log                                  | high     |   0 |   0 |      4 |     18 |             - |                   - |     0% (4) |               0% | yes | provisional |
| secret-in-url-query                            | medium   |   0 |   0 |     11 |     24 |             - |                   - |    0% (11) |               0% | no  | provisional |
| sequelize-dynamic-query-text                   | critical |   0 |   0 |      2 |      4 |             - |                   - |     0% (2) |               0% | no  | thin        |
| server-action-missing-auth                     | high     |   0 |   0 |     13 |     19 |             - |                   - |    0% (13) |               0% | no  | provisional |
| ssrf-redirect-bypass                           | high     |   0 |   0 |      8 |     26 |             - |                   - |     0% (8) |               0% | no  | provisional |
| ssrf-request-url                               | high     |   0 |   0 |      4 |     23 |             - |                   - |     0% (4) |               0% | no  | provisional |
| storage-object-public-acl                      | high     |   0 |   0 |      1 |      3 |             - |                   - |     0% (1) |               0% | yes | thin        |
| template-autoescape-disabled                   | medium   |   0 |   0 |      1 |      9 |             - |                   - |     0% (1) |               0% | yes | thin        |
| terraform-admin-port-open-to-world             | high     |   0 |   0 |      1 |      1 |             - |                   - |     0% (1) |               0% | no  | thin        |
| tls-verification-disabled                      | high     |   0 |   0 |      6 |     17 |             - |                   - |     0% (6) |               0% | yes | provisional |
| typeorm-dynamic-query-text                     | critical |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin        |
| vm-sandbox-escape                              | critical |   0 |   0 |      5 |      6 |             - |                   - |     0% (5) |               0% | no  | thin        |
| weak-password-hash                             | high     |   0 |   0 |      5 |     15 |             - |                   - |     0% (5) |               0% | no  | provisional |
| web-server-legacy-tls                          | medium   |   0 |   0 |      1 |      1 |             - |                   - |     0% (1) |               0% | no  | thin        |
| zip-slip-extraction                            | high     |   0 |   0 |      1 |      2 |             - |                   - |     0% (1) |               0% | no  | thin        |

## a11y

24 rules: 3 measured, 4 provisional, 12 thin, 5 unmeasured

Pooled labelled precision: 98% (246), 95% lower bound 95%

| Rule                            | Impact |  TP |  FP | Missed | Labels | Precision (n) | Precision 95% lower | Recall (n) | Recall 95% lower | Fix | Status      |
| ------------------------------- | ------ | --: | --: | -----: | -----: | ------------: | ------------------: | ---------: | ---------------: | --- | ----------- |
| a11y-competing-autofocus        | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-data-table-missing-headers | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-html-invalid-lang          | medium |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | yes | unmeasured  |
| a11y-invalid-id-reference       | high   |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-video-captions-review      | low    |   0 |   0 |      0 |      0 |             - |                   - |          - |                - | no  | unmeasured  |
| a11y-svg-image-missing-name     | high   |   0 |   1 |      0 |      1 |        0% (1) |                  0% |          - |                - | no  | thin        |
| a11y-html-missing-lang          | medium |  20 |   1 |      0 |     32 |      95% (21) |                 79% |  100% (20) |              86% | yes | provisional |
| a11y-iframe-missing-title       | medium |  20 |   1 |      0 |     23 |      95% (21) |                 79% |  100% (20) |              86% | no  | provisional |
| a11y-missing-form-label         | high   |  63 |   3 |      0 |     73 |      95% (66) |                 89% |  100% (63) |              95% | no  | measured    |
| a11y-aria-hidden-focus          | high   |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | no  | thin        |
| a11y-aria-role-missing-checked  | high   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | no  | thin        |
| a11y-button-missing-name        | high   |   4 |   0 |      0 |      4 |      100% (4) |                 47% |   100% (4) |              47% | no  | thin        |
| a11y-button-missing-type        | medium |   7 |   0 |      0 |      8 |      100% (7) |                 65% |   100% (7) |              65% | yes | thin        |
| a11y-clickable-non-interactive  | high   |  47 |   0 |      1 |     61 |     100% (47) |                 94% |   98% (48) |              90% | no  | measured    |
| a11y-heading-level-skipped      | low    |   4 |   0 |      0 |      5 |      100% (4) |                 47% |   100% (4) |              47% | no  | thin        |
| a11y-img-missing-alt            | high   |  33 |   0 |      0 |     33 |     100% (33) |                 91% |  100% (33) |              91% | no  | measured    |
| a11y-input-missing-autocomplete | low    |   6 |   0 |      0 |     14 |      100% (6) |                 61% |   100% (6) |              61% | yes | provisional |
| a11y-invalid-aria               | high   |   2 |   0 |      0 |      2 |      100% (2) |                 22% |   100% (2) |              22% | yes | thin        |
| a11y-link-text-not-descriptive  | medium |   9 |   0 |      0 |      9 |      100% (9) |                 72% |   100% (9) |              72% | no  | thin        |
| a11y-placeholder-link-action    | medium |   7 |   0 |      0 |      7 |      100% (7) |                 65% |   100% (7) |              65% | no  | thin        |
| a11y-positive-tabindex          | medium |   3 |   0 |      0 |      3 |      100% (3) |                 37% |   100% (3) |              37% | yes | thin        |
| a11y-viewport-zoom-disabled     | high   |  10 |   0 |      0 |     15 |     100% (10) |                 74% |  100% (10) |              74% | yes | provisional |
| a11y-media-autoplay             | medium |   0 |   0 |      0 |      2 |             - |                   - |          - |                - | yes | thin        |
| a11y-nested-interactive         | high   |   0 |   0 |      0 |      1 |             - |                   - |          - |                - | no  | thin        |
