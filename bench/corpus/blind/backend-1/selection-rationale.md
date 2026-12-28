# Backend rule admission, 23 December 2026

The sample covers 12 previously unseen Node.js applications and starters with databases. Projects were selected before inspecting outputs for variety across Express, Nest, Mongoose and Prisma. Known corpus, earlier blind and tuning projects were excluded. The original Unleash URL was inaccessible. The first reserve was forwardemail.net. See the manifest for exact pins.

On Windows, the scanner ran the performance checker with `--all-findings`, without installing project dependencies or using caches. Some type checks had to rely on imported names and schema files. All 12 scans completed. The four rules were fixed in advance. Reviewers considered every site hidden solely by the default visibility policy. Eight projects had no eligible sites.

| Rule                          | Actionable | True but low value | False |
| ----------------------------- | ---------: | -----------------: | ----: |
| password-hash-sync-in-async   |          2 |                  1 |     2 |
| mongoose-missing-lean         |         12 |                 13 |    29 |
| prisma-relation-count-in-list |          0 |                  0 |     0 |
| session-memory-store          |          0 |                  0 |     0 |

Two independent model reviewers examined each site and its callers. They agreed on 55 of 59 three-way verdicts (Cohen’s κ 0.887). A third model reviewer resolved four differences. Low-value matches carry `useful: false` and count as true under the existing admission criteria. These are static judgments. The review did not measure application latency.

The event-loop evidence comes from one additional project, with overlapping call paths. The Mongoose sample is dominated by Growi, where helpers can return query builders and documents with methods. These labels supplement rule admission only. They do not measure recall or replace a separate evaluation of the updated scanner.
