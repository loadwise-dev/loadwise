---
section: Changed
---

Security rule `zip-slip-extraction` now reports node-tar `x`, `extract`, `extractSync` and `Unpack` with `preservePaths: true`, which keeps `..` and absolute entry paths; it is contextual when the archive is a fixed file path. The `regex-from-input` page now lists the library escapes it accepts (`escape-string-regexp`, `lodash.escaperegexp`, lodash, lodash-es and es-toolkit `escapeRegExp`), and tests pin them as silent.
