# Ruling snapshots

Corpus labels cover a sample of findings. A ruling snapshot covers every finding, so a rule that starts reporting 200 new sites or drops 50 shows up in review. The idea comes from the SonarJS `its/ruling` tests.

Once generated, `expected/<repo>/<checker>.json` holds every finding Loadwise reports on eight small-to-medium development repos: NodeGoat, juice-shop, dittofeed, immich, rallly, umami, outline and hoppscotch. The checkers are `perf`, `rel`, `maint`, `sec` and `a11y`. Each entry has these fields:

| Field        | Meaning                                                            |
| ------------ | ------------------------------------------------------------------ |
| `rule`       | Rule id                                                            |
| `file`       | Repo-relative path, or `(outside repo)`                            |
| `lineHash`   | 12-hex hash of the reported line, as in label `code`, or `missing` |
| `contextual` | Whether the finding is hidden from default output                  |
| `confidence` | `confirmed`, `likely`, `possible` or `null`                        |

Line numbers, absolute paths and timings are left out. Edits that only shift lines therefore produce no diff. The file also records the pinned commit, the scan `status` (`complete`, or the scorer's incomplete or not-applicable reason) and the number of skipped files.

## Run

Each repo must sit at its manifest commit under `../loadwise-corpus`, the scorer's default, or under the directory you pass with `--corpus <dir>`. `node dist/scripts/prepare-corpus.js` checks out the pins in `<system temp>/loadwise-corpus`. Then build and run:

```sh
npm run build
npm run bench:ruling                          # check: prints the diff, exits 1 on any difference
npm run bench:ruling:update                   # rewrite the snapshots
npm run bench:ruling -- --bootstrap           # write only the snapshots that do not exist yet
npm run bench:ruling -- --repos NodeGoat      # one repo while working on a rule
```

The scans run three at a time by default (`--concurrency n`), and the eight repos take a few minutes. A checkout that is not at its pinned commit stops the run before scanning. Until `expected/` is committed (a fresh checkout, or a new repo or checker), the check reports `no expected snapshot` for each missing unit and exits 1. Create the initial set with `--bootstrap`, review it like any other update, and commit it. `--bootstrap` never overwrites an existing snapshot. `--update` and `--bootstrap` validate every unit first. They write nothing, and exit 1, if any scan crashed, timed out, produced an invalid report or has a coverage status other than `complete`, not applicable, no source configuration or skipped files.

## Reviewing an update

A snapshot is a change detector, not a precision claim. Every pull request that changes detector behaviour must include the regenerated files, and the reviewer judges the diff:

1. Run `npm run bench:ruling` on the base branch and the pull request. The printed diff lists each added finding with its current `file:line` and each removed finding.
2. Check that every change is explained by the pull request. Each added finding should be a site the rule should report. Each removed finding should be a false positive or a deliberate scope change. A `contextual` or `confidence` change shows up as one removal plus one addition.
3. Copy any decision that matters into a label in `bench/corpus/labels/<repo>.json`. That way the scorer measures it from then on.
4. Treat an unexplained change as a regression even when corpus precision went up.
5. Commit the regenerated `expected/` files in the same pull request. Do not regenerate them in a separate pull request without this review.

Re-pinning a ruling repo changes `commit` and most hashes. Update the snapshots for that repo alone in its own pull request.
