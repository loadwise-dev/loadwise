# Blind holdout sets

Two sets of projects Loadwise was never tuned on, pinned and labelled for the 0.13 release. Each set excluded every repository in an earlier corpus: the [development corpus](../manifest.json), the [holdout](../holdout/manifest.json) and, for fresh-2, fresh-1 too. Projects named anywhere in the Loadwise source, docs or tests were excluded as well. Pins are each project's default-branch head at selection time.

| Set     | Manifest                                                                                 | Labels                    | Sampled from                              |
| ------- | ---------------------------------------------------------------------------------------- | ------------------------- | ----------------------------------------- |
| fresh-1 | [manifest](fresh-1/manifest.json)                                                        | [labels](fresh-1/labels/) | default output                            |
| fresh-2 | [manifest](fresh-2/manifest.json), [selection rationale](fresh-2/selection-rationale.md) | [labels](fresh-2/labels/) | default output and the hidden review list |

Independent agents labelled both sets blind in 2026-12. dokploy's `/proprietary` directories are under a separate license and are excluded; no label points into them.

Both sets now feed the [admission pool](../admission-pool.json), so the rules shown by default are chosen with their labels. Neither set is blind any more. Measure the next release on a new blind set pinned from projects outside every manifest listed here.
