---
section: Changed
---

- Security rules `jwt-sign-without-expiry`, `jwt-verify-without-algorithms`, `weak-password-hash`, `tls-verification-disabled`, `server-action-missing-auth` and `vm-sandbox-escape` now show their proven findings by default. Each rule's page says which form is proven.
- `secret-compared-non-constant-time` no longer reports a comparison with a fixed placeholder shorter than five characters, one that only edits a list, one that only records a secret rotation, or one between two values the same request sent, such as a double-submit CSRF check. A signed cookie counts as a value the request sent.
