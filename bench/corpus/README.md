# Corpus labels

See the [published 0.14.0 accuracy report](reviews/0.14.0.md) for the January 2027 rescan of performance, reliability, maintainability and accessibility across 31 repositories. The [December 2026 scorecard](scorecard.md) preserves the earlier five-checker snapshot, including security.

Labels in `labels/*.json` and `holdout/labels/*.json` mark findings as `tp`, `fp` or `missed`. One label describes one finding. The scorer matches a label to a finding by rule, file and line, and each finding satisfies at most one label. When a line holds two findings of one rule, such as two unused imports, give each its own label; two labels on that line need two findings there. The first label at a line is identified as `<repo> <pillar>/<rule> <file>:<line>`, and later ones get `#2`, `#3` and so on in file order. Never add a second label for a finding that is already labelled.

A label may also carry `code`, a 12-hex sha1 of the labelled line (trimmed, whitespace collapsed). If the line number has shifted, the scorer matches same-rule, same-file findings whose line hashes to `code`, nearest pairs first, independent of label order. When findings run short and the nearest pairs tie between an `fp` label and a `tp` or `missed` label, those labels are reported as `AMBIGUOUS` and left out of the counts. The tied findings stay unlabelled for review. Line text is read from the pinned commit, not the working tree, so local edits cannot change a score. A strict run fails when a repository with hashed labels has no checkout at its pin. The score output reports how many labels matched by hash. The label digest in `scores.json` covers each label's identity, verdict and `code`.

Add or refresh codes with `npm run build && npm run bench:labels:hash`. Repos whose checkout is missing or not at the manifest commit are skipped and named in the output.

## Changing the corpus

Adding repositories to `manifest.json`, changing pins, and adding, removing or re-verdicting labels all change the inputs the baseline in `scores.json` was measured on. Strict checks then report a changed manifest or label digest. Never regenerate `scores.json` or `scorecard.md` from a candidate build to clear that. A changed corpus and a changed detector in one step cannot be told apart. Re-establish the baseline on the new corpus with the build that produced it, then compare the candidate on identical coverage.

1. Land the manifest and label changes in their own reviewed change, without touching `scores.json` or `scorecard.md`.
2. Check out the commit in `scores.json` `provenance.commit` in a separate directory and build it there.
3. From the current checkout, scan every repository with that build: `node dist/scripts/score-corpus.js --loadwise <baseline-checkout> --save-reports <baseline-reports>`.
4. Replay it with `--loadwise <baseline-checkout> --from <baseline-reports> --strict --json`. `skipped` must be empty. Review every `partial` unit and repeat with `--allow-partial` for reviewed parser exclusions. Expect digest changes for the inputs you changed. New repository/checker pairs have no baseline engine or coverage record, so strict replay can also report engine mismatches or coverage changes. Verify that each such difference comes from a new pair. Investigate any lost labels or other failures before promotion.
5. A reviewer promotes it with `--loadwise <baseline-checkout> --from <baseline-reports> --write-scores --reviewed-corpus-change`, adding `--allow-partial` only for reviewed parser exclusions. The scorer accepts this only when the scanning build is the baseline's own commit. It still requires full coverage, matching engines for the repositories the old baseline covered, and the checker precision gates. Refresh `scorecard.md` with `--scorecard` in the same change.
6. Evaluate the candidate build with `--save-reports <candidate-reports>`, then `--from <candidate-reports> --strict`. It now compares against the expanded baseline on the same units and labels. Promote it with `--write-scores` only after that review. For parser exclusions already recorded in the expanded baseline, add `--allow-partial` to both strict replay and promotion.

## Dual labelling

1. Two labellers work independently from the same sample and never see each other's verdicts.
2. `npm run bench:labels:compare -- <labeller-a.json> <labeller-b.json>` prints the agreement rate and every disagreement.
3. An adjudicator resolves each disagreement and writes the final verdict into the label file.
4. Record the agreement rate, the kappa and the adjudicator in the pull request that adds the labels.

`compare-labels` compares the three-level judgement described below: `tp` and `missed` agree, and a difference in `useful` alone is a disagreement. The agreement rate, the disagreement list and Cohen's kappa (overall and per pillar) all use this judgement. Kappa covers only the sites both labellers judged. The raw verdict agreement is printed separately. Raw agreement rewards the majority verdict, while kappa corrects for chance. The literature reports 0.65 to 0.85 between careful annotators. A pillar below about 0.6 usually means its rubric is unclear. Kappa is undefined (`-`) when both labellers used a single category.

## Verdict rubric

Every label answers one question: would a maintainer of this project act on this finding at this site? The answer has three levels.

| Judgement                | Label                                                    | Meaning                                                                                                                                                                   |
| ------------------------ | -------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Actionable true positive | `"verdict": "tp"` (or `"missed"`)                        | The defect is real, and a maintainer would change the code or accept a fix.                                                                                               |
| True but low value       | `"verdict": "tp"` (or `"missed"`) with `"useful": false` | The code has the shape the rule describes, but acting on it is not worth the change. Examples: a lookup over a list that is always tiny, or an admin path that runs once. |
| False positive           | `"verdict": "fp"`                                        | The rule's claim is wrong at this site: the pattern is absent, guarded or unreachable.                                                                                    |

`useful` is optional, and omitting it means an actionable finding. Precision and recall still count a low-value label as a TP, so existing scores do not move. The field keeps "true but nobody would act" apart from "wrong", so the two can be reported and argued separately. Write the reason in `note` in every case.

## Gold subset

Agent labels are checked against a human-adjudicated gold subset.

1. `npm run bench:gold -- --draw [--fraction 0.12] [--seed <text>]` draws a deterministic sample of the development labels into `gold/sample.json`. The sample is stratified by rule: each rule contributes `round(fraction × labels)` sites, with at least one per rule. It holds only the sites (repo, pillar, rule, file, line, code), never verdicts or notes, so the adjudicator judges blind. A later label on a line that already has one carries `occurrence` (2, 3, ...), and its adjudication repeats that value. Redrawing needs `--force`; use it only before adjudication starts.
2. A person, not an agent, reads each site in the pinned checkout. They add one entry per site to `gold/adjudications.json`:

   ```json
   [
     {
       "repo": "Ghost",
       "pillar": "perf",
       "ruleId": "json-stringify-in-loop",
       "file": "ghost/core/core/server/services/example.js",
       "line": 42,
       "verdict": "tp",
       "useful": false,
       "adjudicator": "Full Name",
       "date": "2026-12-16",
       "note": "Runs once per request on a three-item list."
     }
   ]
   ```

   `verdict` is `tp`, `fp` or `missed`. `useful` is optional, as in labels. `adjudicator`, `date` (YYYY-MM-DD) and `note` are required. Never generate this file.

3. `npm run bench:gold -- --agreement [--json]` validates the adjudications against the sample. It then reports the agent-vs-human Cohen's kappa per pillar on the adjudicated sites. Publish the kappa and the adjudicated count with each scorecard refresh. The minimum of one site per rule over-weights rare rules in the pooled kappa, so quote the per-pillar values and treat the overall figure as a summary. When a human verdict differs from the agent label, fix the label in `labels/<repo>.json` in a separate reviewed change.
