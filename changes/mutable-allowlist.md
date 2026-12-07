---
section: Fixed
---

Security rules `path-traversal`, `ssrf-request-url` and `open-redirect` no longer trust a `const` allowlist array or `Set` (`ALLOWED.includes(value) ? value : 'default'`, `if (!ALLOWED.has(value)) return`) once the list is exported, aliased, passed to a function, written through an index or `length`, or changed by a method such as `push` or `add`. Reads such as `map`, `for…of`, spreading or `length` keep the list trusted, and so does a top-level list in a CommonJS file.
