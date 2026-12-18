---
section: Fixed
---

- A `tsconfig.json` extending an unprepared `.astro`, `.nitro`, `.next` or `.output` config is scanned with its own settings instead of failing, as `.nuxt` and `.svelte-kit` already were, and the note names the command that restores full coverage (`astro sync`, `nitro prepare`, `next typegen`).
- `knex-raw-dynamic-text` follows a request value bound into a Knex builder (`where('id', value)`) when `builder.toQuery()` or `builder.toString()` inlines it into raw SQL text, and no longer marks that finding contextual. The rule itself stays hidden by the strict default.
- `floating-promise` reports an untyped `.then(() => ...)` or `.finally(() => ...)` chain left as a statement in async plain JavaScript, such as a transaction promise whose rollback goes unhandled.
- `http-call-without-timeout` reports `fetch(url, { ...options })` when `options` is a parameter of a private method or unexported function and every caller passes options without a `signal`.
