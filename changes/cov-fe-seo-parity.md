---
section: Added
---

Nuxt, SvelteKit and Angular equivalents of the Next.js SEO and data rules: `nuxt-missing-route-metadata`, `nuxt-client-fetched-page-content`, `nuxt-fetch-waterfall` and `nuxt-sitewide-noindex`; `svelte-missing-route-metadata`, `svelte-client-fetched-page-content` and `svelte-load-fetch-waterfall`; and `angular-route-missing-title`. Nuxt and SvelteKit pages are read through their `<script>` blocks, so a page without one is not checked. Noindex in HTML shells (`src/app.html`, `src/index.html`, a Vite `index.html`) is left out because no performance pass reads `.html` files yet.
