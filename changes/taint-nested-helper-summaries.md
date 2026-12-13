---
section: Fixed
---

- Security taint analysis follows a local helper that wraps another local helper, so `exec(clean(req.query.x))` is reported when `clean` only forwards its argument through a second helper. Helpers that sanitize, ignore the argument or recurse without returning it stay clean. A recursive helper that swaps its own parameters, such as `f(a, b) { return c ? a : f(b, a); }`, does not hide the flow of its second argument, and helper chains that reach the depth limit are summarized once per depth instead of once per call site. Findings through nested helper calls do not depend on which sink is checked first, so full, changed-file and editor scans agree.
- `loadwise sec` prints one note on stderr when its taint analysis stopped at a limit (call-chain depth, helpers too long to summarize, or call sites capped at 2000 same-named calls resolved per function for a very common name, where the note counts every function whose call sites were capped), because data flow through those functions was not followed and a finding may be missing.
