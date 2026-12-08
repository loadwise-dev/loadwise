---
section: Fixed
---

The `ssrf-request-url` and `open-redirect` rules trace whole URL objects from h3's `getRequestURL` at URL destinations, including through local aliases. An unconditional assignment of a complete fixed `href` can establish a trusted destination before use.
