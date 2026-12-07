---
section: Fixed
---

Security rule `ssrf-request-url` now treats a bracket write with a literal key (`url['href'] = req.query.url`, `url['host'] = …`) like the matching property write when it decides whether a `const` `URL` has a fixed origin, so request data written that way after the fixed `protocol` and `host` is reported, and fixed values written that way still keep the request quiet. A write through a key that is not a literal (`url[key] = …`) now keeps the finding.
