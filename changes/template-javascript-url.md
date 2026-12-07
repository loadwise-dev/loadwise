---
section: Added
---

Security rule `template-javascript-url` flags a bound value at the start of a Vue or Svelte `href`, form `action`/`formaction` or iframe `src`, where a `javascript:` URL runs script. A route query value is reported; any other value is contextual, since a template does not show its source. Constant starts such as `/`, `#` or `https://` and SvelteKit `$app/paths` values stay quiet.
