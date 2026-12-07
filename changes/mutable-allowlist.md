---
section: Fixed
---

Security rules `path-traversal`, `ssrf-request-url` and `open-redirect` no longer trust a `const` allowlist array or `Set` (`ALLOWED.includes(value) ? value : 'default'`, `if (!ALLOWED.has(value)) return`) once its own file aliases it, passes it to a function, writes it through an index or `length`, or changes it with a method such as `push` or `add`. Reads such as `map`, `for…of`, spreading or `length` keep the list trusted, and so do exporting it and a top-level list in a CommonJS file. A list imported from another file now counts as an allowlist too, under the same rules for its declaring file.
