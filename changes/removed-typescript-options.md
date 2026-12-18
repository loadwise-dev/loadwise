---
section: Fixed
---

TypeScript source scans with the default JavaScript engine no longer stop on a tsconfig that still sets an option TypeScript 6 removed, such as `suppressImplicitAnyIndexErrors`, `suppressExcessPropertyErrors`, `noStrictGenericChecks`, `preserveValueImports`, `noImplicitUseStrict`, `charset` or `out`. Those options only silence errors or shape emit, so the scan drops them and reads the same types.
