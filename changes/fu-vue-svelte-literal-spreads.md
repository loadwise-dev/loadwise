---
section: Changed
---

The Vue and Svelte template URL rule checks inline object-literal attribute spreads when the written attribute can be determined without guessing which value overrides it, including numeric keys, a later method, setter or data property that replaces a URL key, and Vue `.href`-style `.prop` shorthand bindings. Slot bindings of elements past the template nesting limit stay shadowed only until their own end tag.
