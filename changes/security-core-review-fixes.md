---
section: Fixed
---

- `insecure-cipher` no longer reports a Node IV that `randomFillSync` or a computed `Buffer.alloc` fill replaces before use, or the IV of a `createDecipheriv` call, and recognises the RFC 3394 key-wrap IV through an aliased `node:buffer` import.
- The `insecure-cipher` fix that renames the algorithm to `aes-256-gcm` is now offered only for a broken or ECB algorithm on `createCipheriv` with a fresh IV. It is no longer offered for fixed-IV findings, which would turn a reused IV into a reused GCM nonce, or for decipher calls, which would stop existing data from decrypting.
- The `mysql-dynamic-query-text` and `prisma-raw-unsafe-dynamic` fixes now apply to real findings. They decline an interpolation in double quotes or backticks, and the Prisma fix also declines one in single quotes, so a placeholder never lands inside a string literal.
- `hardcoded-secret` reads each object literal once for its sample-persona check, so a large translation catalog or generated map no longer scans in quadratic time.
- `plaintext-password-storage` no longer reports a password passed to a project service method that hashes it before its own write.
- `server-action-missing-auth` no longer reports sign-in, sign-up and password-reset actions. Read-named actions with only recognized query calls are contextual because the data may be private. Calls to unverified helpers still receive a default finding.
- `weak-password-hash` no longer skips a whole file because it mentions `WWW-Authenticate` or digest auth. Only the function that computes the hash, or an HTTP Digest HA1 value joined as `username:realm:password` from a realm-named middle part and a password-named last part, is exempt.
- `jwt-weak-secret-literal` now reports `jsonwebtoken` imported under any name and a `jose` key held in a `const` built by `new TextEncoder().encode('...')`.
- `weak-password-hash` and `weak-hash` now recognise hyphenated digest names such as `'sha-1'` and `'SHA-256'`.
- `loadwise sec -p <folder>` now prints a note when the folder has sources but no `tsconfig.json`, `jsconfig.json` or `package.json`, instead of passing without checking them.
- The PostgreSQL identifier guard no longer accepts a regex character range such as `[!-~]` that covers quotes or semicolons.
- The `insecure-random-for-secret` fix now works in a file that already imports `randomInt` from `node:crypto`.
- The `path-traversal` fix wraps the one runtime path segment, also when a literal file name follows it, and is not offered when two runtime segments follow the base.
- The `dockerfile-add-remote-url` fix keeps the carriage return in a CRLF Dockerfile.
