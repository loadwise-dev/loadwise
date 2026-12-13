---
section: Fixed
---

- An `import.meta.glob(...)` pattern or an unresolved import behind a tsconfig `paths` alias, such as `@modules/*.ts` or a generated `~/helpers/graphql`, now applies to the folder the alias maps to. Before, it marked `unreferenced-file` and `unused-export` findings in every package of a monorepo as possibly loaded.
