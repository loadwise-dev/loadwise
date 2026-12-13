---
section: Fixed
---

- `json-stringify-in-loop` reports serialization in seed and demo-data scripts as contextual instead of as a request-path finding.
- `find-then-create-race` ignores a comment that mentions a unique constraint, a lock or a serializable transaction; code and string literals still count as protection, as does a `.watch(` call (a Redis WATCH). Comments are removed without changing the spacing of the code.
- `async-route-unhandled-rejection` reads the installed Express version when package.json declares a range with no major (such as `>=4 <6` or `workspace:*`), and does not report `app.get` handlers in files and projects that show no sign of Express.
