---
section: Fixed
---

- Keep selected maintainability findings in generated GraphQL documents, JavaScript bundles, WebAssembly bindings, framework files and documented upstream copies available with `--all-findings`. Hand-written casts and pairs of local implementations still receive the usual checks.
- Keep unused exports in explicitly generated files and JSX items rendered in individually keyed cells available with `--all-findings`. Ignore expected SQL in inline snapshots when collecting migration indexes.
- Recover valid JSX in a `.ts` file when ordinary TypeScript parsing fails. The scan explains when to rename the file to `.tsx`.
- Recognize more loop queries through Mongoose models and Knex factories, repeated lookups with a destructured key, and returned promises that adopt a rejection. Existing default visibility rules still apply.
