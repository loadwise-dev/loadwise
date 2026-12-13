---
section: Fixed
---

- `next-client-fetched-page-content` now reports a page that hands its state setter straight to the promise chain, such as `fetch(url).then((response) => response.json()).then(setItems)`.
- `next-client-fetched-page-content`, `nuxt-client-fetched-page-content` and `svelte-client-fetched-page-content` now look past an earlier fetch that fills only state the page never renders, so a later fetch that fills the rendered list is still reported.
- `next-missing-route-metadata` no longer counts the `<title>` inside an inline `<svg>`, such as a logo in the root layout, as the page title.
- `nuxt-client-fetched-page-content` now honours a matching `routeRules` `ssr: false` for dynamic pages such as `pages/products/[id].vue`, and `nuxt-fetch-waterfall` now matches route rules without the route-group folder, such as `'/deals'` for `pages/(shop)/deals.vue`. A single-segment `'/*'` rule no longer covers a catch-all page.
- Nuxt and SvelteKit page checks now read and parse `nuxt.config`, plugins, app shells and shared layouts once per scan instead of once per page.
