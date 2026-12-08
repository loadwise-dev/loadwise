---
section: Changed
---

The security taint sources now cover more SvelteKit and Nuxt/h3 entry points: a universal `+page.ts` or `+layout.ts` `load` for `ssrf-request-url` and `open-redirect` only (it also runs on the server during the first render), SvelteKit handlers exported through a value export list or named in `actions`, including through TypeScript expression wrappers, `url.href`, Nuxt event handlers declared apart and passed to `defineEventHandler` by name, including through TypeScript expression wrappers, h3 helpers called through a namespace import such as `h3.getQuery(event)`, and h3 `getRequestURL(event)`. The scanner still omits `url.origin` and `url.host` because their provenance depends on deployment settings.
