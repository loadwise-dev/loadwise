---
section: Fixed
---

Source scans no longer stop on a tsconfig that still sets an option TypeScript removed, such as `suppressImplicitAnyIndexErrors`, `suppressExcessPropertyErrors`, `noStrictGenericChecks`, `preserveValueImports`, `noImplicitUseStrict`, `charset` or `out`. Those options only silence errors or shape emit, so they do not change the types the scan reads.
