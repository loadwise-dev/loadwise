---
section: Fixed
---

`open-redirect` no longer reports a redirect to the request's own path (`req.url`, `req.originalUrl`, `req.path` or a Next.js request URL, alone or as the first value of a `+` or template chain) when the route that serves the handler starts with a fixed literal segment, such as a NestJS controller prefix from a string, constant or string enum member (also imported from another file), or an Express route with a literal first segment. That path starts with `/` and the segment, so it cannot name another host. A route that starts with a parameter, a prefix that cannot be resolved, a substring of the path and a query value named like the path keep the finding.
