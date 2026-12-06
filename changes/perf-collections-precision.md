---
section: Fixed
---

Performance rules `array-repeated-membership` and `reduce-copy-accumulator` now bound unchanged `.split('.')` arrays and resolve callers across sibling `tsconfig.json` / `jsconfig.json` programs (including CommonJS `require()` destructuring).
