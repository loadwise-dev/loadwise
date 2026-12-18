---
section: Fixed
---

`swallowed-error` no longer reports a `try` block that only reads or writes `localStorage` or `sessionStorage`, which throws in private mode or when storage is blocked; a parse (`JSON.parse`, `atob`, `decodeURI*`, `new URL`) whose result is assigned to a variable declared earlier with `let`, so a failure leaves the variable as it was; a fallback that follows a success exit; or a success flag the code reads after the `try`. A parse that follows awaited work, an assignment to a property, and a storage call mixed with other work keep the finding.
