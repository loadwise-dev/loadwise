---
section: Fixed
---

Security taint rules such as `path-traversal` and `ssrf-request-url` no longer trust a `const` allowlist array or `Set` (`ALLOWED.includes(value) ? value : 'default'`, `if (!ALLOWED.has(value)) return`) that is exported, passed to a function or modified with `push`, `add` or an index write. The list now has to pass the same read-only check as a `Map.has` filename allowlist.
