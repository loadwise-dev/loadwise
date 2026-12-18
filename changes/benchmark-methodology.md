---
section: Added
---

- Corpus scoring reports repo-clustered 95% intervals for precision and recall per rule and per checker (`intervals` and `ruleClusters` in `--json` output). `npm run bench:precision-gap` lists the development-versus-holdout precision gap per rule and marks rules whose intervals do not overlap as overfit.
- `npm run bench:rule-gate` decides on interval bounds rather than point estimates and needs labelled sites from at least two repos. With `--holdout-from` it requires `--holdout-purpose` and shows the scorer's warnings. It recommends showing a hidden rule only when the rule-admission criterion admits it (at least 8 sites from two repos, 60% precision and a 35% Wilson lower bound over the pooled sites), and hiding a rule only when the Wilson upper bound is below 20%. The repo-clustered interval is reported alongside. Rules without enough evidence for a decision are listed as `insufficient-evidence`.
- Holdout runs require `--holdout-purpose` and append to `bench/corpus/holdout/consultations.json`. Once one pinned holdout set exceeds its consultation budget, the scorer warns.
- `npm run bench:ruling` compares every finding on eight pinned development repos with committed snapshots in `bench/ruling/expected`, and prints the diff. `npm run bench:ruling:update` rewrites the snapshots for review.
- `npm run bench:labels:compare` reports Cohen's kappa per pillar. Labels may mark a true finding as not worth acting on with `"useful": false`. `npm run bench:gold` draws a blind, rule-stratified gold sample and reports agent-versus-human kappa from human adjudications.
