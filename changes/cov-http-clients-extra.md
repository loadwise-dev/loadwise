---
section: Changed
---

- Security rule `ssrf-redirect-bypass` now covers ky (`ky(url)`, `ky.get(url)`, cleared by `redirect: 'manual'` or `'error'`) and superagent requests sent without `.redirects(0)`.
- Performance rule `whole-payload-in-memory` now reports downloads buffered whole only to be written out through axios (`responseType: 'arraybuffer'`), got (`.buffer()`, `responseType: 'buffer'`), undici `request` bodies and ky.
- Reliability rule `retry-without-backoff` now reports superagent's `.retry(count)`, which resends a failed request with no delay.
