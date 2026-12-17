# Development corpus trim analysis (0.13)

Tool: `npm run bench:corpus:coverage -- --timings <score-corpus --json output> [--keep-required <n>] [--ignore-singletons] [--json]`.
Items are labelled `(pillar/rule, verdict)` pairs plus frameworks inferred from each checkout's `package.json` (root and `apps/*`, `packages/*`).
Scan cost is the per-repo wall time (`timings`) from the 0.13 candidate run: 102.8 minutes across 28 repos (ToolJet was skipped there, so it counts as 0 and is always kept here).
Times come from a parallel run, so they rank repos rather than predict wall-clock time.

## Result

The corpus is already tight. Most repos hold labelled sites that no or one other repo covers (the full run found 107 items below 2 covering repos), so the strict target of two covering repos per item only allows two drops.

| Tier | Rule                                                                          | Drop                                                                                                             | Time saved     | Labels in dropped repos | Items left uncovered                                                                                                                                                        |
| ---- | ----------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- | -------------- | ----------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A    | every item covered by 2 repos where possible (default)                        | typebot.io, rallly                                                                                               | 2.8 min (3%)   | 151 of 2,875            | none                                                                                                                                                                        |
| B    | every item covered by 1 repo (`--keep-required 1`)                            | directus, immich, umami, typebot.io, rallly                                                                      | 10.3 min (10%) | 370                     | none                                                                                                                                                                        |
| C    | B, ignoring items only one repo has (`--keep-required 1 --ignore-singletons`) | documenso, formbricks, Ghost, immich, infisical, payload, strapi, postiz-app, trigger.dev, typebot.io, dittofeed | 48.2 min (47%) | 977                     | 22, including frameworks mongoose, remix, fastify and rules such as `perf/index-missing-foreign-key:tp`, `perf/react-missing-cleanup:tp`, `perf/sequential-http-in-loop:tp` |

Recommended keep set: tier B (24 repos, drop directus, immich, umami, typebot.io, rallly). Nothing labelled is lost, and each dropped repo has no sole-covered item and at most five thin ones (see below). Tier C is the option when time matters more than rare-rule coverage; its losses are mostly single-site `fp` labels and a few `tp` rules that would then have no development evidence.

## Cost against unique contribution

`sole` = items no other repo covers; `thin` = items exactly one other repo covers. Sorted by cost.

| Repo                                        | min     | labels | sole | thin | Sole items (first)                                                   |
| ------------------------------------------- | ------- | ------ | ---- | ---- | -------------------------------------------------------------------- |
| infisical                                   | 8.8     | 126    | 1    | 4    | perf/pg-query-in-loop:fp                                             |
| cal.com                                     | 8.7     | 216    | 10   | 7    | many (reduce-copy-accumulator:missed, request-number-unvalidated:tp) |
| formbricks                                  | 8.7     | 62     | 3    | 2    | prisma-query-in-loop:missed, prisma-raw-unsafe-dynamic:fp            |
| Ghost                                       | 8.5     | 118    | 1    | 6    | perf/node-sync-fs-in-async:missed                                    |
| n8n                                         | 8.4     | 190    | 8    | 11   | array-repeated-membership:tp, retry-without-backoff:tp               |
| twenty                                      | 7.8     | 107    | 7    | 1    | graphql-n-plus-one-resolver:tp/fp                                    |
| medusa                                      | 7.3     | 90     | 1    | 2    | perf/json-roundtrip-clone:tp                                         |
| lobe-chat                                   | 5.2     | 110    | 7    | 5    | drizzle-query-in-loop:fp                                             |
| documenso                                   | 5.2     | 131    | 3    | 6    | index-missing-foreign-key:tp, orm-deep-offset:tp                     |
| directus                                    | 5.0     | 109    | 0    | 5    | none                                                                 |
| payload                                     | 4.9     | 67     | 1    | 3    | framework:mongoose                                                   |
| strapi                                      | 3.5     | 48     | 1    | 2    | sec/typeorm-dynamic-query-text:fp                                    |
| novu                                        | 3.4     | 174    | 8    | 4    | service-query-in-loop:tp                                             |
| trigger.dev                                 | 2.9     | 103    | 6    | 2    | redis-command-in-loop:fp                                             |
| typebot.io                                  | 2.3     | 92     | 0    | 0    | none                                                                 |
| hoppscotch                                  | 2.1     | 98     | 5    | 5    | graphql-n-plus-one-resolver:missed                                   |
| immich                                      | 2.0     | 55     | 0    | 1    | none                                                                 |
| PeerTube                                    | 1.4     | 99     | 5    | 3    | angular-template-method-call:fp                                      |
| outline                                     | 1.1     | 69     | 4    | 2    | framework:koa                                                        |
| dub, dittofeed, ghostfolio, postiz-app      | 0.7-0.8 | 65-110 | 1-5  | 1-6  | cheap, keep                                                          |
| actual, juice-shop, umami, rallly, NodeGoat | 0.3-0.6 | 36-97  | 0-12 | 0-7  | cheap, keep (umami and rallly are tier B drops)                      |

Cheap-to-scan repos are not worth dropping; the saving comes from directus, immich, typebot.io (tier B) and, if accepted, infisical, formbricks, Ghost (tier C) at 26 minutes between them for 3 to 6 sole items each.
