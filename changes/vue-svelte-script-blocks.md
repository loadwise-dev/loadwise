---
section: Changed
---

The source checks now read the `<script>` blocks of Vue and Svelte components that a project's `tsconfig.json` or `jsconfig.json` includes, so rules such as `dom-layout-thrashing`, `dom-xss-sink`, `frontend-storage-secret-token` and `postmessage-missing-origin-check` see component code, not only `.ts` and `.js` modules. Findings point at the component's own line and column and carry no automatic fix. A component whose script does not parse is listed as skipped. `vue-watch-missing-cleanup` also recognizes `onMounted` imported from Nuxt's `#imports` or auto-imported by Nuxt.
