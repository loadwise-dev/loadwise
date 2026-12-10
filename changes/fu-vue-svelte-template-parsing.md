---
section: Fixed
---

The Vue and Svelte template URL rule records skipped component coverage even when raw HTML analysis is disabled. It decodes Svelte attribute text character references and follows literal interpolations until the first dynamic value in Vue and Svelte bindings.
