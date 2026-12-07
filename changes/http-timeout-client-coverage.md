---
section: Changed
---

Reliability rule `http-call-without-timeout` now also checks got, undici `request` and `fetch`, node-fetch, superagent chains and Node `http`/`https` `request`/`get`, and its fix adds each library's own limit (`timeout: { request }` for got, `.timeout()` for superagent, `req.setTimeout(…, () => req.destroy(…))` for `http.request`). ky is left out because it has a 10 s default timeout.
