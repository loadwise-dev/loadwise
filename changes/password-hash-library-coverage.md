---
section: Changed
---

- Security rule `weak-password-hash` now also flags work factors below the OWASP minimums: `argon2` and `@node-rs/argon2` with `argon2d` or a `memoryCost` too small for its `timeCost`, `crypto.pbkdf2` iterations, and `crypto.scrypt` `N` for password-named input. The new options `minArgon2MemoryCost`, `minPbkdf2Iterations` and `minScryptCost` set the minimums.
- Security rule `bcrypt-low-cost` now checks `@node-rs/bcrypt`.
- Performance rule `password-hash-sync-in-async` now covers `@node-rs/bcrypt` (including `verifySync`) and the `@node-rs/argon2` sync calls `hashSync`, `hashRawSync` and `verifySync`.
